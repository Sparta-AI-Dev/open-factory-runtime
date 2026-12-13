package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/spf13/cobra"
)

func (o *cliOptions) cancelCommand() *cobra.Command {
	c := &cobra.Command{GroupID: "history", Use: "cancel ID", Short: "Cancel active work", Args: cobra.ExactArgs(1)}

	return o.bind(c, func(ctx context.Context, rt *runtime.Runtime, args []string) error {
		if err := rt.Open(false); err != nil {
			return err
		}
		r, err := rt.Store.Get(args[0])
		if err != nil {
			return err
		}
		return rt.Cancel(r, nil)
	}, configOnly)
}

func (o *cliOptions) runsCommand() *cobra.Command {
	var logs, artifacts, publish bool
	c := &cobra.Command{GroupID: "history", Use: "runs [ID]", Short: "List standalone runs or show one run", Args: cobra.MaximumNArgs(1)}
	c.Flags().BoolVar(&logs, "logs", false, "show the transcript for ID")
	c.Flags().BoolVar(&artifacts, "artifacts", false, "list saved files for ID")
	c.Flags().BoolVar(&publish, "publish", false, "publish a completed run's verified patch as a pull request")
	c.MarkFlagsMutuallyExclusive("logs", "artifacts", "publish")

	c.PreRunE = func(c *cobra.Command, args []string) error {
		if (len(args) == 0 || args[0] == "") && (logs || artifacts || publish) {
			return fmt.Errorf("an ID is required for logs, artifacts or publish")
		}
		return nil
	}
	return o.bind(c, func(ctx context.Context, rt *runtime.Runtime, args []string) error {
		if rt.Config.Service.Deployment != "" {
			return fmt.Errorf("service-managed state: use the authenticated /v1/runs API")
		}
		if publish {
			pub, err := rt.Publish(ctx, args[0], runtime.PublishOptions{}, nil)
			if err != nil {
				return err
			}
			return o.printValue(pub)
		}
		if e := rt.Admin(false, true); e != nil {
			return e
		}
		if len(args) == 0 {
			var out []map[string]string
			after := ""
			for {
				rows, err := rt.Store.Page(after, 100)
				if err != nil {
					return err
				}
				for _, r := range rows {
					after = r.ID
					out = append(out, map[string]string{"id": r.ID, "status": r.Status, "gate": r.Gate})
				}
				if len(rows) < 100 {
					break
				}
			}
			return o.printValue(out)
		}
		load := rt.Store.Summary
		if logs || artifacts || c.Name() != "runs" {
			load = rt.Store.Get
		}
		r, e := load(args[0])
		if e != nil {
			return e
		}
		switch {
		case logs || c.Name() == "logs":
			return o.printValue(strings.Join(r.History, "\n"))
		case artifacts || c.Name() == "artifacts":
			return o.printValue(r.Artifacts)
		case c.Name() == "inspect":
			if r.PatchRef != "" {
				r.Patch, e = rt.Store.Read(ctx, r.ID, r.PatchRef)
				if e != nil {
					return e
				}
			}
			return o.printValue(*r)
		default:
			out := map[string]any{"id": r.ID, "status": r.Status, "stage": r.Stage, "gate": r.Gate, "question": r.GatePrompt, "version": r.Version, "error": r.Error}
			if r.Repository != "" {
				out["repository"] = r.Repository
			}
			if r.Revision != "" {
				out["revision"] = r.Revision
			}
			if r.Publication != nil {
				out["publication"] = r.Publication
			}
			return o.printValue(out)
		}
	}, configOnly)
}

func (o *cliOptions) storageCommand() *cobra.Command {
	c := &cobra.Command{Use: "storage", GroupID: "tools", Short: "Administer storage"}
	var from, reason string
	var apply bool
	add := func(use, help string, n int, fn action, multiFn func(context.Context, *runtime.Host, []string) error) *cobra.Command {
		sub := &cobra.Command{Use: use, Short: help, Args: cobra.ExactArgs(n)}
		o.bind(sub, fn, configOnly)
		if multiFn != nil {
			single := sub.RunE
			sub.RunE = func(c *cobra.Command, args []string) error {
				if o.config != "" {
					cfg, err := o.settings()
					if err != nil {
						return err
					}
					if cfg.IsMulti() {
						h := runtime.NewHost(cfg)
						defer h.Close()
						return multiFn(c.Context(), h, args)
					}
				}
				return single(c, args)
			}
		}
		c.AddCommand(sub)
		return sub
	}
	ready := func(err error) error {
		if err != nil {
			return err
		}
		return o.printValue("schema v2 ready")
	}
	add("init", "Provision storage", 0,
		func(ctx context.Context, rt *runtime.Runtime, _ []string) error { return ready(rt.Provision(ctx)) },
		func(ctx context.Context, h *runtime.Host, _ []string) error { return ready(h.Provision(ctx)) },
	)
	add("status", "Check existing storage", 0,
		func(ctx context.Context, rt *runtime.Runtime, _ []string) error { return ready(rt.Admin(false, true)) },
		func(ctx context.Context, h *runtime.Host, _ []string) error { return ready(h.Admin(false, true)) },
	)
	offline := func(*cobra.Command, []string) error {
		if o.config == "" {
			return fmt.Errorf("offline administration requires explicit --config")
		}
		return nil
	}
	migrate := add("migrate", "Preview or apply a v1 import", 0, func(ctx context.Context, rt *runtime.Runtime, _ []string) error {
		old, err := runtime.ReadConfig(from)
		if err != nil {
			return err
		}
		report, err := rt.Migrate(ctx, old, apply)
		if err != nil {
			return err
		}
		return o.printValue(report)
	}, nil)
	migrate.PreRunE = offline
	migrate.Flags().StringVar(&from, "from", "", "v1 source configuration")
	migrate.MarkFlagRequired("from")
	migrate.Flags().BoolVar(&apply, "apply", false, "import into an empty destination")
	abandon := add("abandon ID", "Record an unresolved attempt as abandoned", 1,
		func(ctx context.Context, rt *runtime.Runtime, args []string) error {
			return rt.Abandon(ctx, args[0], reason)
		},
		func(ctx context.Context, h *runtime.Host, args []string) error {
			return h.Abandon(ctx, args[0], reason)
		},
	)
	abandon.PreRunE = offline
	abandon.Flags().StringVar(&reason, "reason", "", "operator evidence for abandonment")
	abandon.MarkFlagRequired("reason")
	return c
}
