package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/provider"
)

// providersFile is the part of the estate this command needs.
type providersFile struct {
	Providers map[string]domain.ProviderSpec
	Routing   domain.Routing
}

func providersCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: codedrip providers check [--estate PATH]")
	}
	fs := flag.NewFlagSet("providers check", flag.ContinueOnError)
	estatePath := fs.String("estate", defaultEstatePath(), "path to the estate.yaml")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	est, err := estate.Load(*estatePath)
	if err != nil {
		return err
	}
	return checkProviders(context.Background(), providersFile{Providers: est.Providers, Routing: est.Routing}, stdout)
}

func checkProviders(ctx context.Context, f providersFile, stdout io.Writer) error {
	ids := make([]string, 0, len(f.Providers))
	for id := range f.Providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	built := map[string]provider.Provider{}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PROVIDER\tKIND\tMODEL\tMAX SENSITIVITY\tSTATE")
	for _, id := range ids {
		spec := f.Providers[id]
		spec.ID = id
		if spec.MaxSensitivity == "" {
			spec.MaxSensitivity = domain.Public
		}
		p, err := provider.New(spec)
		if err != nil {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\tdown: %v\n", id, spec.Kind, spec.Model, spec.MaxSensitivity, err)
			continue
		}
		built[id] = p
		upCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		state := "up"
		if err := p.Up(upCtx); err != nil {
			state = "down: " + err.Error()
		}
		cancel()
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", id, spec.Kind, spec.Model, spec.MaxSensitivity, state)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	router := provider.NewRouter(built, f.Routing)
	_, _ = fmt.Fprintln(stdout)
	tw = tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ROLE\tSENSITIVITY\tPICKS")
	roles := []domain.Role{domain.RoleWriter, domain.RoleChecker, domain.RoleGrader, domain.RoleChat}
	for _, role := range roles {
		for _, sens := range []domain.Sensitivity{domain.Public, domain.Internal, domain.Private} {
			picks := "would wait"
			if p, err := router.Pick(ctx, role, sens); err == nil {
				picks = p.Spec().Label()
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", role, sens, picks)
		}
	}
	return tw.Flush()
}
