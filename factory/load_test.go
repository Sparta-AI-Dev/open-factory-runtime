package factory

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamples(t *testing.T) {
	filepath.WalkDir("../examples", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			t.Fatal(e)
		}
		if d.Name() == "factory.yaml" {
			if _, e = Load(filepath.Dir(p)); e != nil {
				t.Error(p, e)
			}
		}
		return nil
	})
}
func TestInvalid(t *testing.T) {
	for _, addition := range []string{"name: duplicate", "bogus: true", "blueprint: {worker: foreman, start: {to: nope}, stages: {stage: {worker: foreman, prompt: ok, to: end}}}"} {
		root := t.TempDir()
		if e := os.CopyFS(root, os.DirFS("../examples/hello-world")); e != nil {
			t.Fatal(e)
		}
		p := filepath.Join(root, "factory.yaml")
		b, _ := os.ReadFile(p)
		os.WriteFile(p, append(b, []byte(addition+"\n")...), 0644)
		if _, e := Load(root); e == nil {
			t.Error(addition)
		}
	}
}
func TestOverrides(t *testing.T) {
	a := Resolve(Map{"secrets": []any{"one"}, "runner": "docker", "harness": Map{"type": "codex", "reasoningLevel": "high"}}, Map{"secrets": []any{}, "runner": nil, "harness": Map{"type": nil, "reasoningLevel": nil}})
	if len(List(a["secrets"])) != 0 || a["runner"] != "docker" || Obj(a["harness"])["reasoningLevel"] != nil || !strings.EqualFold(Str(Obj(a["harness"])["type"]), "codex") {
		t.Fatal(a)
	}
}

func TestStageContextMustBeProse(t *testing.T) {
	for _, field := range []string{"inputs: [change]", "outputs: {file: patch}"} {
		root := t.TempDir()

		// Validate the stage field before cross-resource checks.
		data := "schemaVersion: '0.1'\nname: demo\nrepositories: []\nworkerDefaults: {harness: {type: mock, model: ''}}\nblueprint: {worker: foreman, start: {to: design}, stages: {design: {worker: foreman, prompt: test, " + field + ", to: end}}}\n"
		if err := os.WriteFile(filepath.Join(root, "factory.yaml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "OFR100") || !strings.Contains(err.Error(), strings.Split(field, ":")[0]) {
			t.Fatalf("%s: %v", field, err)
		}
	}
}
