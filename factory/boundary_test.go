package factory

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundaries(t *testing.T) {
	for _, dir := range []string{".", "../plugin", "../plugins/agents", "../plugins/runners"} {
		paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, e := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if e != nil {
				t.Fatal(e)
			}
			for _, imp := range file.Imports {
				dep := strings.Trim(imp.Path.Value, "\"")
				if strings.HasPrefix(dep, "github.com/Sparta-AI-Dev/open-factory-runtime/") && dep != "github.com/Sparta-AI-Dev/open-factory-runtime/spec" && dep != "github.com/Sparta-AI-Dev/open-factory-runtime/plugin" {
					t.Errorf("%s imports %s", path, dep)
				}
			}
		}
	}
}
