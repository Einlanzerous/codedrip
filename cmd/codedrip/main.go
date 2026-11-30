// Command codedrip is CodeDrip's single static binary: the HTTP API with the
// web app embedded, and (later) the source, provider and generation commands.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Einlanzerous/codedrip/internal/api"
	"github.com/Einlanzerous/codedrip/internal/app"
	"github.com/Einlanzerous/codedrip/internal/source"
)

// version is stamped at build time with -ldflags "-X main.version=...".
//
// It defaults to EMPTY, not to "dev": an -X flag passed with an empty value
// overwrites whatever default is written here, so the fallback has to live in
// code (PRINCIPLES §4). buildVersion() is the only reader.
var version = ""

// commit is the full 40-char git SHA, stamped the same way.
var commit = ""

// releaseVersion is the only shape a build may report: bare MAJOR.MINOR.PATCH.
// A prerelease suffix is refused too, because `git describe` output such as
// 0.1.0-3-gabc1234 is a valid prerelease string and must never be reported as
// a release (PRINCIPLES §4). A `v` prefix, `latest` and a blank all fall
// through to "dev".
var releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func buildVersion() string {
	if !releaseVersion.MatchString(version) {
		return "dev"
	}
	return version
}

// buildCommit reports the stamped sha only if it is a full 40-hex lowercase
// one: the delivery ledger compares by equality, so an abbreviated sha is a
// wrong claim and nil (JSON null) is the honest answer (PRINCIPLES §4).
func buildCommit() *string {
	if len(commit) != 40 || strings.ToLower(commit) != commit {
		return nil
	}
	if _, err := hex.DecodeString(commit); err != nil {
		return nil
	}
	c := commit
	return &c
}

// commands is the subcommand table; nothing else in main needs to change to
// add one.
var commands = map[string]func(args []string, stdout io.Writer) error{
	"serve":     serve,
	"sources":   sourcesCmd,
	"providers": providersCmd,
	"version":   versionCmd,
	"generate":  generateCmd,
}

const usage = "usage: codedrip <serve|sources|providers|generate|version>\n  codedrip serve [--estate PATH] [--addr ADDR]\n  codedrip sources sync [--estate PATH]\n  codedrip providers check [--estate PATH]\n  " + generateUsage

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "codedrip: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, err := fmt.Fprintln(stdout, usage)
		return err
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q (%s)", args[0], usage)
	}
	return cmd(args[1:], stdout)
}

func versionCmd(_ []string, stdout io.Writer) error {
	_, err := fmt.Fprintln(stdout, buildVersion())
	return err
}

func newLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, nil))
}

// defaultEstatePath is $CODEDRIP_ESTATE, else ~/.codedrip/estate.yaml.
func defaultEstatePath() string {
	if p := os.Getenv("CODEDRIP_ESTATE"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "estate.yaml"
	}
	return filepath.Join(home, ".codedrip", "estate.yaml")
}

func serve(args []string, _ io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	estatePath := fs.String("estate", defaultEstatePath(), "path to the estate.yaml (default $CODEDRIP_ESTATE or ~/.codedrip/estate.yaml)")
	addr := fs.String("addr", ":4022", "listen address")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger := newLogger(os.Stderr)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.Open(ctx, *estatePath, logger)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	logger.Info("estate loaded", "path", a.Estate.Path, "estate", a.Estate.ID, "store", a.Estate.Store)

	deps := api.Deps{Version: buildVersion(), Commit: buildCommit(), App: a}
	if acc := a.Estate.Access; acc != nil {
		if v := devVerifier(logger); v != nil {
			deps.Verifier = v
		} else {
			v, err := api.NewVerifier(*acc, logger)
			if err != nil {
				return fmt.Errorf("access: %w", err)
			}
			deps.Verifier = v
			// The first fetch runs in the background so a Cloudflare outage
			// does not stop the local path from serving; a request that needs
			// keys before it lands fetches them itself.
			go func() {
				if err := v.Refresh(ctx); err != nil {
					logger.Warn("cfaccess: first key fetch failed; assertions are refused until one succeeds", "error", err.Error())
				}
				v.Run(ctx)
			}()
		}
		logger.Info("identity from Cloudflare Access", "team_domain", acc.TeamDomain, "owners", len(acc.Owners))
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.New(deps),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := a.Queue.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("queue stopped", "error", err.Error())
		}
	}()
	// Sync at startup and hourly, and the daily generation run.
	go a.Generate.Schedule(ctx)

	errc := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", *addr, "version", buildVersion())
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

func sourcesCmd(args []string, stdout io.Writer) error {
	const sub = "usage: codedrip sources sync [--estate PATH]"
	if len(args) == 0 || args[0] != "sync" {
		return errors.New(sub)
	}
	fs := flag.NewFlagSet("sources sync", flag.ContinueOnError)
	estatePath := fs.String("estate", defaultEstatePath(), "path to the estate.yaml (default $CODEDRIP_ESTATE or ~/.codedrip/estate.yaml)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.Open(ctx, *estatePath, newLogger(os.Stderr))
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	results, err := a.Syncer.Sync(ctx)
	if err != nil {
		return err
	}
	return printSync(stdout, results)
}

// printSync writes the sync table and fails if any source did.
func printSync(w io.Writer, results []source.Result) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tSHA\tFILES\tAI/TOTAL COMMITS\tERROR")
	failed := 0
	for _, r := range results {
		msg := ""
		if r.Err != nil {
			failed++
			msg = strings.ReplaceAll(r.Err.Error(), "\n", " ")
			_, _ = fmt.Fprintf(tw, "%s\t-\t-\t-\t%s\n", r.SourceID, msg)
			continue
		}
		sha := r.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d/%d\t\n", r.SourceID, sha, r.Files, r.AICommits, r.TotalCommits)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d sources failed to sync", failed, len(results))
	}
	return nil
}
