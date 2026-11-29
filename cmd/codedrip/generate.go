package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Einlanzerous/codedrip/internal/app"
	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/generate"
)

const generateUsage = "codedrip generate [--estate PATH] [--topic T | --source ID --path P] [--n N] [--wait]"

// generateCmd enqueues generate jobs. With --wait it runs the queue in this
// process until those jobs, and the check jobs they start, have finished or
// are waiting for a provider, then prints what landed.
func generateCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	estatePath := fs.String("estate", defaultEstatePath(), "path to the estate.yaml (default $CODEDRIP_ESTATE or ~/.codedrip/estate.yaml)")
	topic := fs.String("topic", "", "write about a free-text topic, from the estate files that match it")
	sourceID := fs.String("source", "", "source id of a named file (with --path)")
	path := fs.String("path", "", "path of a named file (with --source)")
	n := fs.Int("n", 1, "how many generate jobs: curriculum files, or topic matches, or runs over the named file")
	wait := fs.Bool("wait", false, "run the queue here until the jobs finish, then print the items")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: " + generateUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := app.Open(ctx, *estatePath, newLogger(os.Stderr))
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()

	jobs, err := a.Generate.Propose(ctx, generate.ProposeRequest{Topic: *topic, SourceID: *sourceID, Path: *path, N: *n})
	if err != nil {
		return err
	}
	for _, j := range jobs {
		_, _ = fmt.Fprintf(stdout, "queued generate job %s\n", j.ID)
	}
	if !*wait {
		return nil
	}

	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	qdone := make(chan error, 1)
	go func() { qdone <- a.Queue.Run(qctx) }()

	ids := make([]string, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	finished, err := waitJobs(ctx, a, ids)
	cancel()
	<-qdone
	if err != nil {
		return err
	}
	return report(ctx, a, finished, stdout)
}

// waitJobs polls until every tracked job is done, failed or waiting, adding
// the check jobs each finished generate job starts.
func waitJobs(ctx context.Context, a *app.App, ids []string) ([]domain.Job, error) {
	tracked := map[string]bool{}
	order := append([]string{}, ids...)
	for _, id := range ids {
		tracked[id] = true
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		var out []domain.Job
		settled := true
		for i := 0; i < len(order); i++ {
			j, err := a.Store.GetJob(ctx, order[i])
			if err != nil {
				return nil, err
			}
			switch j.State {
			case domain.JobDone, domain.JobFailed, domain.JobWaiting:
			default:
				settled = false
			}
			if j.Kind == domain.JobGenerate && j.State == domain.JobDone {
				var res generate.GenerateResult
				if json.Unmarshal(j.Result, &res) == nil {
					for _, cj := range res.CheckJobs {
						if !tracked[cj] {
							tracked[cj] = true
							order = append(order, cj)
							settled = false
						}
					}
				}
			}
			out = append(out, *j)
		}
		if settled {
			return out, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func report(ctx context.Context, a *app.App, jobs []domain.Job, w io.Writer) error {
	drafts, blocked, landed := 0, 0, 0
	var itemIDs []string
	for _, j := range jobs {
		switch {
		case j.State == domain.JobFailed:
			_, _ = fmt.Fprintf(w, "\njob %s (%s) failed: %s\n", j.ID, j.Kind, j.Error)
		case j.State == domain.JobWaiting:
			_, _ = fmt.Fprintf(w, "\njob %s (%s) is waiting for a provider: %s\n", j.ID, j.Kind, j.Error)
		case j.Kind == domain.JobGenerate:
			var res generate.GenerateResult
			if json.Unmarshal(j.Result, &res) == nil {
				drafts += res.Drafts
				blocked += len(res.Blocked)
				itemIDs = append(itemIDs, res.Blocked...)
				_, _ = fmt.Fprintf(w, "\njob %s wrote %d drafts from %s:%s lines %s (%d blocked, %d to check)%s\n",
					j.ID, res.Drafts, res.SourceID, res.Path, res.Lines, len(res.Blocked), len(res.CheckJobs), note(res.Note))
			}
		case j.Kind == domain.JobCheck:
			var res generate.CheckResult
			if json.Unmarshal(j.Result, &res) == nil {
				landed++
				itemIDs = append(itemIDs, res.ItemID)
			}
		}
	}
	states := map[domain.ItemState]int{}
	for _, id := range itemIDs {
		it, err := a.Store.GetItem(ctx, id)
		if err != nil {
			return err
		}
		states[it.State]++
		printItem(w, it)
	}
	_, _ = fmt.Fprintf(w, "\n%d drafts: %d blocked at once, %d checked by a second model; items now %d approved, %d proposed, %d blocked\n",
		drafts, blocked, landed, states[domain.StateApproved], states[domain.StateProposed], states[domain.StateBlocked])
	return nil
}

func note(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

func printItem(w io.Writer, it domain.Item) {
	kind := string(it.Type)
	if it.Kind != "" {
		kind += "/" + string(it.Kind)
	}
	_, _ = fmt.Fprintf(w, "\n[%s] %s  %s  %s  %q  (item %s)\n", strings.ToUpper(string(it.State)), kind, it.Service, it.Domain, it.Concept, it.ID)
	_, _ = fmt.Fprintf(w, "  prompt: %s\n  answer: %s\n", it.Prompt, it.Answer)
	x := it.Excerpt
	_, _ = fmt.Fprintf(w, "  quote:  %s:%s lines %d-%d at %s\n", x.SourceID, x.Path, x.StartLine, x.EndLine, short(x.SHA))
	for _, l := range strings.Split(x.Quote, "\n") {
		_, _ = fmt.Fprintf(w, "          | %s\n", l)
	}
	for _, c := range it.Checks {
		_, _ = fmt.Fprintf(w, "  check %-17s %-4s %s\n", c.ID, c.Outcome, c.Detail)
	}
	for i, c := range it.Citations {
		where := c.URL
		if c.Kind == domain.CiteEstate {
			where = c.SourceID + ":" + c.Path
		}
		_, _ = fmt.Fprintf(w, "  cite[%d] %s resolved=%t %s\n", i, c.Kind, c.Resolved, where)
	}
	for _, c := range it.Claims {
		cite := ""
		if c.Citation != nil {
			cite = fmt.Sprintf(" [cite %d]", *c.Citation)
		}
		_, _ = fmt.Fprintf(w, "  claim %-8s %s%s (%s)\n", c.Status, c.Text, cite, c.Note)
	}
	if it.BlockReason != "" {
		_, _ = fmt.Fprintf(w, "  blocked: %s\n", it.BlockReason)
	}
	_, _ = fmt.Fprintf(w, "  written_by=%s checked_by=%s\n", it.WrittenBy, orNone(it.CheckedBy))
}

func orNone(s string) string {
	if s == "" {
		return "(none: blocked before the model check)"
	}
	return s
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
