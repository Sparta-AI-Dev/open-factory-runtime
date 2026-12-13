package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/intake"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"github.com/spf13/cobra"
)

func (o *cliOptions) result(r *storage.Run, err error) error {
	if err != nil {
		if r != nil {
			return fmt.Errorf("run %s: %w", r.ID, err)
		}
		return err
	}
	return o.printValue(r)
}

func (o *cliOptions) runCommand() *cobra.Command {
	var worker, ref string
	c := &cobra.Command{GroupID: "work", Use: "run [prompt]", Short: "Give the team one task and exit", Args: cobra.MaximumNArgs(1)}
	c.Example = "  ofr run \"Review the README\"\n  ofr run --agent codex --image my-codex:local --repo . \"Review the README\""
	c.Flags().StringVar(&worker, "worker", "", "worker to run")
	c.Flags().StringVar(&ref, "ref", "", "forge branch, tag or commit to fetch")

	return o.bind(c, func(ctx context.Context, rt *runtime.Runtime, args []string) error {
		var prompt string
		if len(args) > 0 {
			prompt = args[0]
		}
		return o.result(rt.Run(ctx, runtime.Request{Prompt: prompt, Worker: worker, Ref: ref}))
	}, newRun)
}

func (o *cliOptions) resumeCommand() *cobra.Command {
	var answer string
	c := &cobra.Command{GroupID: "history", Use: "resume ID", Short: "Continue a queued or waiting run", Args: cobra.ExactArgs(1)}

	c.Flags().StringVar(&answer, "answer", "", "human gate response")
	return o.bind(c, func(ctx context.Context, rt *runtime.Runtime, args []string) error {
		return o.result(rt.Resume(ctx, args[0], answer))
	}, execution)
}

func (o *cliOptions) startCommand() *cobra.Command {
	var addr string
	c := &cobra.Command{GroupID: "work", Use: "start", Short: "Start the configured service, webhooks and schedules", Args: cobra.ExactArgs(0)}
	c.Example = "  ofr init --template webhook\n  export OFR_WEBHOOK_TOKEN=$(openssl rand -hex 32)\n  ofr storage init --config service.yaml\n  ofr start --config service.yaml"
	c.Flags().StringVar(&addr, "listen", "127.0.0.1:8080", "HTTP bind address")

	c.PreRunE = func(*cobra.Command, []string) error {
		if o.config == "" {
			return fmt.Errorf("start requires an explicit --config with persistent service settings")
		}
		return nil
	}
	c.RunE = func(c *cobra.Command, args []string) error {
		cfg, err := o.settings()
		if err != nil {
			return err
		}
		if cfg.IsMulti() {
			h := runtime.NewHost(cfg)
			defer h.Close()
			fmt.Fprintln(os.Stderr, "Starting multi-factory deployment", cfg.Service.Deployment, "listener at", addr)
			return intake.StartHost(c.Context(), h, addr)
		}
		rt, err := runtime.New(o.root, cfg)
		if err != nil {
			return err
		}
		defer rt.Close()
		if len(rt.Factory.Automations) == 0 && len(rt.Config.Service.Clients) == 0 {
			fmt.Fprintln(os.Stderr, "No automations configured. Add a webhook or schedule to receive new tasks.")
		}
		fmt.Fprintln(os.Stderr, "Starting", rt.Factory.Name, "listener at", addr)
		return intake.Start(c.Context(), rt, addr)
	}
	return c
}

func (o *cliOptions) dispatchCommand() *cobra.Command {
	var event, provider, kind, delivery string
	c := &cobra.Command{GroupID: "work", Use: "dispatch", Short: "Execute matching automations from a trusted event", Args: cobra.ExactArgs(0)}
	c.Flags().StringVar(&event, "event", "", "JSON payload file, or - for stdin")
	c.Flags().StringVar(&provider, "provider", "", "event source")
	c.Flags().StringVar(&kind, "type", "", "event name")
	c.Flags().StringVar(&delivery, "delivery", "", "event delivery ID")

	return o.bind(c, func(ctx context.Context, rt *runtime.Runtime, args []string) error {
		var e error
		if event == "" || provider == "" || kind == "" {
			return fmt.Errorf("supply --event FILE --provider SOURCE --type EVENT")
		}
		var b []byte
		if event == "-" {
			b, e = io.ReadAll(os.Stdin)
		} else {
			b, e = os.ReadFile(event)
		}
		if e != nil {
			return e
		}
		var payload factory.Map
		if e = json.Unmarshal(b, &payload); e != nil {
			return e
		}
		runs, err := intake.DispatchContext(ctx, rt, plugin.Event{Provider: provider, Event: kind, Delivery: delivery, Payload: payload})
		if err != nil {
			return err
		}
		for _, r := range runs {
			if err = rt.Execute(ctx, r); err != nil {
				return err
			}
		}
		return o.printValue(runs)
	}, newRun)
}
