package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/agents"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/forges"
	"github.com/Sparta-AI-Dev/open-factory-runtime/runtime"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"github.com/Sparta-AI-Dev/open-factory-runtime/templates"
	"github.com/spf13/cobra"
)

// Set at build time by the release packaging script.
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e := command().ExecuteContext(ctx); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

type cliOptions struct {
	root, config string
	asJSON       bool
}

func command() *cobra.Command {
	o := &cliOptions{}
	cmd := &cobra.Command{Use: "ofr", Version: version, Short: "Run a team of coding agents on demand or in response to events", SilenceErrors: true, SilenceUsage: true}
	cmd.AddGroup(
		&cobra.Group{ID: "work", Title: "Set up and run a factory"},
		&cobra.Group{ID: "history", Title: "Review and manage runs"},
		&cobra.Group{ID: "tools", Title: "Configuration and diagnostics"},
	)
	flags := cmd.PersistentFlags()
	flags.StringVarP(&o.root, "factory", "f", "", "factory directory (default .factory or current factory)")
	flags.StringVar(&o.config, "config", "", "trusted deployment configuration")
	flags.BoolVar(&o.asJSON, "json", false, "emit machine-readable JSON")
	cmd.Example = "  ofr init\n  ofr run \"Review the README\"\n  ofr run --image alpine:3.22 \"Try Docker\""

	cmd.PersistentPreRunE = func(c *cobra.Command, args []string) error {
		if o.root != "" {
			return nil
		}
		o.root = ".factory"
		if _, err := os.Lstat("factory.yaml"); !os.IsNotExist(err) {
			o.root = "."
		} else if info, err := os.Lstat(o.root); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("choose a linked factory explicitly with -f")
		}
		return nil
	}
	cmd.AddCommand(o.initCommand(), o.validateCommand(), o.planCommand(), o.runCommand(), o.dispatchCommand(), o.startCommand(), o.resumeCommand(), o.cancelCommand(), o.runsCommand(), o.storageCommand())
	o.compatibility(cmd)
	return cmd
}

func (o *cliOptions) printValue(x any) error {
	if !o.asJSON {
		switch v := x.(type) {
		case string:
			fmt.Println(v)
			return nil
		case *storage.Run:
			if v != nil {
				fmt.Println(v.ID, v.Status)
				fmt.Println(v.Output)
				if v.Gate != "" {
					fmt.Println(v.Gate, v.GatePrompt)
				}
				return nil
			}
		}
	}
	enc := json.NewEncoder(os.Stdout)
	if !o.asJSON {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(x)
}

func (o *cliOptions) settings() (runtime.Config, error) {
	config := o.config
	if config == "" {
		home, _ := os.UserHomeDir()
		p := filepath.Join(home, ".ofr", "config.yaml")
		if _, err := os.Stat(p); err == nil {
			config = p
		}
	}

	if config == "" {
		return runtime.Config{}, nil
	}
	return runtime.ReadConfig(config)
}

type action func(context.Context, *runtime.Runtime, []string) error

type flagSet int

const (
	configOnly flagSet = iota
	execution
	newRun
)

func (o *cliOptions) bind(c *cobra.Command, execute action, mode flagSet) *cobra.Command {
	var agent, image, repo, digest string
	var trusted, memory bool
	if mode != configOnly {
		flags := c.Flags()
		flags.StringVar(&agent, "agent", "", "coding tool to use for compatible workers")
		flags.StringVar(&image, "image", "", "run each worker in this Docker image")
		flags.StringVar(&repo, "repo", "", "local Git checkout to snapshot")
		flags.StringVar(&digest, "plan-digest", "", "require resolved digest")
		flags.BoolVar(&trusted, "trusted", false, "allow the agent to run on this host")
		if mode == newRun {
			flags.BoolVar(&memory, "ephemeral", false, "discard state and artifacts after exit")
		}
		c.MarkFlagsMutuallyExclusive("image", "trusted")
	}
	c.RunE = func(c *cobra.Command, args []string) error {
		cfg, e := o.settings()
		if e != nil {
			return e
		}
		if agent != "" {
			cfg.Override = agent
		}
		if image != "" {
			cfg.Image = image
		}
		if trusted {
			cfg.Trusted = true
		}
		if repo != "" {
			cfg.Repository = repo
		}
		if memory {
			cfg.Storage.State.Type = "memory"
			cfg.Storage.Artifacts.Type = "memory"
		}
		rt, e := runtime.New(o.root, cfg)
		if e != nil {
			return e
		}
		defer rt.Close()
		if digest != "" && rt.Plan.Digest != digest {
			return fmt.Errorf("OFR201: digest mismatch")
		}

		return execute(c.Context(), rt, args)
	}
	return c
}

func (o *cliOptions) initCommand() *cobra.Command {
	var template, ref string
	c := &cobra.Command{GroupID: "work", Use: "init", Short: "Create a factory from the built-in team or a shared template", Args: cobra.ExactArgs(0)}
	c.Flags().StringVar(&template, "template", "default", "default, webhook, local folder, or HTTPS Git repository")
	c.Flags().StringVar(&ref, "ref", "", "branch or tag of an HTTPS Git template")
	c.Example = "  ofr init\n  ofr init --template webhook\n  ofr init --template ../team-factory -f .factory\n  ofr init --template https://github.com/ORG/TEMPLATE.git --ref v1.0.0"

	c.RunE = func(c *cobra.Command, args []string) error {
		root, ctx := o.root, c.Context()
		if err := templates.Install(ctx, root, template, ref); err != nil {
			return err
		}
		if o.asJSON {
			return o.printValue(map[string]string{"factory": root, "template": template})
		}
		fmt.Printf("Created %s from %s\n", filepath.Join(root, "factory.yaml"), template)
		if template == "webhook" {
			fmt.Println("Set OFR_WEBHOOK_TOKEN before starting the listener for POST /webhooks/task.")
		}
		return nil
	}
	return c
}

func (o *cliOptions) validateCommand() *cobra.Command {
	c := &cobra.Command{GroupID: "tools", Use: "validate", Short: "Check OFS definitions without execution", Args: cobra.ExactArgs(0)}

	c.RunE = func(c *cobra.Command, args []string) error {
		fac, e := factory.Load(o.root)
		if e != nil {
			return e
		}
		return o.printValue(map[string]string{"valid": fac.Name, "digest": fac.Digest})
	}
	return c
}

func (o *cliOptions) capabilities(onlyAgents bool) error {
	cfg, e := o.settings()
	if e != nil {
		return e
	}
	tools := map[string]string{}
	for k, v := range agents.Programs {
		tools[k] = v
	}
	for k, v := range cfg.Agents {
		if v.Command != "" {
			tools[k] = v.Command
		}
	}
	if onlyAgents {
		return o.printValue(tools)
	}
	return o.printValue(map[string]any{"agents": tools, "forges": forges.Supported, "runners": []string{"local", "docker", "agentcore"}, "sources": []string{"webhook", "schedule", "dispatch"}, "state": []string{"memory", "sqlite", "postgres"}, "artifacts": []string{"memory", "filesystem", "s3", "azure-blob", "gcs"}})
}

func (o *cliOptions) planCommand() *cobra.Command {
	var capabilities bool
	c := &cobra.Command{GroupID: "tools", Use: "plan", Short: "Show selected tools, checkout and missing requirements", Args: cobra.ExactArgs(0)}
	c.Flags().BoolVar(&capabilities, "capabilities", false, "list configured tools without opening a factory")

	o.bind(c, func(ctx context.Context, rt *runtime.Runtime, args []string) error {
		if e := o.printValue(rt.Plan); e != nil {
			return e
		}
		if rt.Config.Service.Deployment != "" {
			return rt.ServiceCheck()
		}
		return rt.Ready()
	}, execution)
	plan := c.RunE
	c.RunE = func(c *cobra.Command, args []string) error {
		if capabilities {
			return o.capabilities(false)
		}
		if o.config != "" {
			cfg, err := o.settings()
			if err != nil {
				return err
			}
			if cfg.IsMulti() {
				h := runtime.NewHost(cfg)
				blocked := h.ValidateStatic()
				if err := o.printValue(map[string]any{"mode": "multi-factory", "deployment": cfg.Service.Deployment, "factories": len(cfg.Factories), "blocked": blocked}); err != nil {
					return err
				}
				if len(blocked) > 0 {
					return fmt.Errorf("OFR200: %s", strings.Join(blocked, "; "))
				}
				return nil
			}
		}
		return plan(c, args)
	}
	return c
}
