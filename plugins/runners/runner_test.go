package runners

import (
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"os"
	"testing"
)

func TestDocker(t *testing.T) {
	if os.Getenv("OFR_TEST_DOCKER") != "1" {
		t.Skip("requires docker")
	}
	d := Docker{"alpine:3.22", true}
	dir := t.TempDir()
	out, e := d.Execute(t.Context(), plugin.Command{Program: "sh", Args: []string{"-c", "echo ok > result && cat result"}, Dir: dir})
	if e != nil || out != "ok" {
		t.Fatal(out, e)
	}
}
