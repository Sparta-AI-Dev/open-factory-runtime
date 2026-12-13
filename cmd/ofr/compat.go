package main

import (
	"fmt"
	"github.com/spf13/cobra"
	"os"
)

var diagnostics = map[string]string{"OFR100": "Schema violation. Check the reported resource against the pinned OFS v0.1 schema.", "OFR101": "Declare exactly one workerRole: foreman.", "OFR102": "A referenced resource is missing. Check path names.", "OFR200": "Missing or unsupported runtime capability. Run ofr plan.", "OFR201": "Execution plan changed. Restore the pinned inputs or plan a new run."}

func (o *cliOptions) compatibility(root *cobra.Command) {
	add := func(c *cobra.Command, use, hint string) {
		c.Hidden = true
		c.Use = use
		c.Args = cobra.ExactArgs(1)
		c.PreRun = func(*cobra.Command, []string) { fmt.Fprintln(os.Stderr, "Deprecated command. Use", hint) }
		root.AddCommand(c)
	}
	for _, name := range []string{"inspect", "logs", "artifacts"} {
		hint := "runs ID"
		if name != "inspect" {
			hint += " --" + name
		}
		c := o.runsCommand()
		c.ResetFlags()
		c.PreRunE = nil
		add(c, name+" ID", hint)
	}
	doctor := o.planCommand()
	add(doctor, "doctor", "plan")
	doctor.Args = cobra.NoArgs
	for _, name := range []string{"agents", "plugins"} {
		c := &cobra.Command{RunE: func(*cobra.Command, []string) error { return o.capabilities(name == "agents") }}
		add(c, name, "plan --capabilities")
		c.Args = cobra.NoArgs
	}
	add(&cobra.Command{RunE: func(c *cobra.Command, args []string) error {
		msg := diagnostics[args[0]]
		if msg == "" {
			return fmt.Errorf("unknown code")
		}
		return o.printValue(msg)
	}}, "explain CODE", "the diagnostic index in docs/cli.md")
}
