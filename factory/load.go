// Package factory reads and resolves OFS v0.1 without loading plugins or executing code.
package factory

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/Sparta-AI-Dev/open-factory-runtime/spec"
	"go.yaml.in/yaml/v3"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type Map = map[string]any

func Obj(x any) Map    { m, _ := x.(Map); return m }
func Str(x any) string { s, _ := x.(string); return s }
func List(x any) []any { l, _ := x.([]any); return l }

type Doc struct {
	Data Map
	Body string
}
type Factory struct {
	Name, Foreman, Digest                                           string
	Root                                                            Map
	Workers, Automations, Runners, Webhooks, Scorers, Suites, Tasks map[string]Doc
	Skills                                                          map[string]string
	Stages                                                          map[string]Map
	Parent                                                          map[string]string
	Gates                                                           map[string][]string
}

func Load(dir string) (*Factory, error) {
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	f := &Factory{Stages: map[string]Map{}, Parent: map[string]string{}, Gates: map[string][]string{}, Skills: map[string]string{}}
	hash := sha256.New()
	read := func(p string) ([]byte, error) {
		if !filepath.IsLocal(p) {
			return nil, fmt.Errorf("path outside factory: %q", p)
		}
		for q := p; q != "."; q = filepath.Dir(q) {
			s, e := root.Lstat(q)
			if e != nil {
				return nil, e
			}
			if s.Mode()&os.ModeSymlink != 0 || q == p && !s.Mode().IsRegular() {
				return nil, fmt.Errorf("unsafe resource %s", q)
			}
		}
		b, e := root.ReadFile(p)
		if e == nil {
			fmt.Fprintf(hash, "%q:%x\n", p, sha256.Sum256(b))
		}
		return b, e
	}
	patterns := []struct {
		kind, glob string
		dst        *map[string]Doc
	}{
		{"factory", "factory.yaml", nil},
		{"worker", "workers/*/worker.md", &f.Workers},
		{"automation", "automations/*/automation.md", &f.Automations},
		{"runner", "runners/*.yaml", &f.Runners},
		{"webhook", "webhooks/*.yaml", &f.Webhooks},
		{"scorer", "scorers/*/scorer.md", &f.Scorers},
		{"benchmark-suite", "benchmarks/*/suite.yaml", &f.Suites},
		{"benchmark-task", "benchmarks/*/tasks/*.yaml", &f.Tasks}}
	for _, p := range patterns {
		names := []string{"factory.yaml"}
		if p.dst != nil {
			*p.dst = map[string]Doc{}
			names, e = fs.Glob(root.FS(), p.glob)
			if e != nil {
				return nil, e
			}
		}
		for _, name := range names {
			path := name

			b, err := read(path)
			if err != nil {
				return nil, err
			}
			d, err := parse(path, b, f.Gates)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if err = spec.Validate(p.kind, d.Data); err != nil {
				return nil, fmt.Errorf("OFR100 %s: %w", path, err)
			}
			if p.dst == nil {
				f.Root = d.Data
				f.Name = Str(d.Data["name"])
				continue
			}
			id := strings.Split(filepath.ToSlash(path), "/")[1]
			if p.kind == "runner" || p.kind == "webhook" {
				id = strings.TrimSuffix(id, ".yaml")
			}
			if p.kind == "benchmark-task" {
				id += "/" + strings.TrimSuffix(filepath.Base(path), ".yaml")
			}
			(*p.dst)[id] = d
		}
	}
	skillRoots := []string{"skills"}
	for _, worker := range Keys(f.Workers) {
		skillRoots = append(skillRoots, "workers/"+worker+"/skills")
	}
	for _, dir := range skillRoots {
		if err := f.loadSkills(root.FS(), dir, read); err != nil {
			return nil, err
		}
	}
	if e = f.check(); e != nil {
		return nil, e
	}
	for _, name := range Keys(f.Stages) {
		s := f.Stages[name]
		if file := Str(Obj(s["prompt"])["file"]); file != "" {
			b, err := read(file)
			if err != nil {
				return nil, err
			}
			s["prompt"] = string(b)
		}
	}
	f.Digest = fmt.Sprintf("%x", hash.Sum(nil))
	return f, nil
}

// Grouping directories do not change a skill's name. Reject ambiguous
// definitions in one scope, but allow workers to override shared skills.
func (f *Factory) loadSkills(tree fs.FS, dir string, read func(string) ([]byte, error)) error {
	names := map[string]string{}
	return fs.WalkDir(tree, dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			if file == dir && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("unsafe resource %s", file)
		}
		if d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		parent := path.Dir(file)
		if parent == dir {
			return fmt.Errorf("skill requires a named directory: %s", file)
		}
		name := path.Base(parent)
		if prior := names[name]; prior != "" {
			return fmt.Errorf("duplicate skill %q in %s and %s", name, prior, file)
		}
		names[name] = file
		data, err := read(file)
		if err != nil {
			return err
		}
		f.Skills[dir+"/"+name+"/SKILL.md"] = string(data)
		return nil
	})
}

func Keys[T any](m map[string]T) []string {
	var a []string
	for k := range m {
		a = append(a, k)
	}
	sort.Strings(a)
	return a
}
func parse(path string, b []byte, gates map[string][]string) (Doc, error) {
	var d Doc
	if strings.HasSuffix(path, ".md") {
		lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(string(b), "\r\n", "\n"), "\r", "\n"), "\n")
		i := 1
		for i < len(lines) && lines[i] != "---" {
			i++
		}
		if lines[0] != "---" || i == len(lines) {
			return d, fmt.Errorf("missing frontmatter fences")
		}
		b = []byte(strings.Join(lines[1:i], "\n"))
		if len(bytes.TrimSpace(b)) == 0 {
			b = []byte("{}")
		}
		d.Body = strings.Join(lines[i+1:], "\n")
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var n yaml.Node
	if e := dec.Decode(&n); e != nil {
		return d, e
	}
	if dec.Decode(new(any)) != io.EOF {
		return d, fmt.Errorf("expected one YAML document")
	}
	if e := n.Decode(&d.Data); e != nil {
		return d, e
	}
	if path == "factory.yaml" {
		gateOrder(n.Content[0], "", gates)
	}
	raw, e := json.Marshal(d.Data)
	if e != nil {
		return d, e
	}
	d.Data = nil
	return d, json.Unmarshal(raw, &d.Data)
}
func gateOrder(n *yaml.Node, key string, out map[string][]string) {
	if n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		if k == "gates" && v.Kind == yaml.MappingNode {
			for j := 0; j < len(v.Content); j += 2 {
				out[key] = append(out[key], v.Content[j].Value)
			}
		} else {
			gateOrder(v, k, out)
		}
	}
}

// Resolve applies field-specific inheritance without mutating the original documents.
func Resolve(layers ...Map) Map {
	out := Map{}
	for _, m := range layers {
		for k, v := range m {
			if v == nil {
				continue
			}
			switch k {
			case "harness":
				h := Obj(out[k])
				if h == nil {
					h = Map{}
				}
				for name, val := range Obj(v) {
					if val != nil || name == "reasoningLevel" || name == "auth" {
						h[name] = val
					}
				}
				delete(out, "model")
				out[k] = h
			case "model":
				delete(out, "harness")
				out[k] = v
			case "requiredRepos":
				out[k] = append(List(out[k]), List(v)...)
			default:
				out[k] = v
			}
		}
	}
	return out
}
