package factory

import (
	"fmt"
	"github.com/robfig/cron/v3"
	"net/http"
	"strings"
)

// RepositoryForge resolves the single-forge shorthand used by OFS declarations.
func (f *Factory) RepositoryForge(repo Map) string {
	forge := Str(repo["codeForge"])
	if enabled := List(f.Root["codeForges"]); forge == "" && len(enabled) == 1 {
		return Str(enabled[0])
	}
	return forge
}

// MatchesRepository also accepts an unqualified reference when the factory
// has validated that its owner and name are unambiguous.
func MatchesRepository(ref Map, forge, owner, name string) bool {
	return ref["owner"] == owner && ref["name"] == name && (ref["codeForge"] == nil || ref["codeForge"] == forge)
}

func (f *Factory) check() error {
	bp := Obj(f.Root["blueprint"])
	for n, w := range f.Workers {
		if w.Data["workerRole"] == "foreman" {
			if f.Foreman != "" {
				return fmt.Errorf("multiple foremen")
			}
			f.Foreman = n
		}
		if _, ok := w.Data["spawnableBy"]; ok && bp != nil {
			return fmt.Errorf("%s: spawnableBy conflicts with blueprint", n)
		}
		for _, p := range List(w.Data["spawnableBy"]) {
			if f.Workers[Str(p)].Data == nil || p == n {
				return fmt.Errorf("invalid spawn relationship for %s", n)
			}
		}
	}
	if f.Foreman == "" {
		return fmt.Errorf("OFR101: expected one foreman")
	}
	if bp != nil {
		if bp["worker"] != f.Foreman {
			return fmt.Errorf("root worker must be foreman")
		}
		if e := f.scope(bp, "", map[string]bool{f.Foreman: true}); e != nil {
			return e
		}
	}
	for _, repo := range List(f.Root["repositories"]) {
		if len(List(f.Root["codeForges"])) > 1 && Obj(repo)["codeForge"] == nil {
			return fmt.Errorf("ambiguous repository forge")
		}
	}
	for _, group := range []map[string]Doc{f.Automations, f.Workers, f.Scorers, f.Suites, {"workerDefaults": {Data: Obj(f.Root["workerDefaults"])}, "scorerDefaults": {Data: Obj(f.Root["scorerDefaults"])}}} {
		for name, d := range group {
			for key, set := range map[string]bool{"runner": f.Runners[Str(d.Data["runner"])].Data != nil, "worker": f.Workers[Str(d.Data["worker"])].Data != nil, "stage": f.Stages[Str(d.Data["stage"])] != nil} {
				if d.Data[key] != nil && !set {
					return fmt.Errorf("OFR102 %s: unknown %s %v", name, key, d.Data[key])
				}
			}
			for _, ref := range List(d.Data["requiredRepos"]) {
				matches := 0
				for _, repo := range List(f.Root["repositories"]) {
					b := Obj(repo)
					if MatchesRepository(Obj(ref), f.RepositoryForge(b), Str(b["owner"]), Str(b["name"])) {
						matches++
					}
				}
				if matches != 1 {
					return fmt.Errorf("%s: invalid repository reference", name)
				}
			}
		}
	}
	for name, a := range f.Automations {
		unnamed := 0
		for _, item := range List(a.Data["triggers"]) {
			t := Obj(item)
			s := Obj(t["schedule"])
			if t["provider"] == "schedule" {
				if t["event"] != "cron_fired" {
					return fmt.Errorf("%s: invalid schedule event", name)
				}
				if _, e := cron.ParseStandard(Str(s["cron"])); e != nil {
					return e
				}
				if s["name"] == nil {
					unnamed++
				}
			} else if s != nil {
				return fmt.Errorf("%s: unexpected schedule", name)
			}
		}
		if unnamed > 1 {
			return fmt.Errorf("%s: multiple unnamed schedules", name)
		}
	}
	for name, h := range f.Webhooks {
		if key := Str(h.Data["deliveryIdHeader"]); key != "" {
			switch http.CanonicalHeaderKey(key) {
			case "Authorization", "Cookie", "Proxy-Authorization", "X-Api-Key", "Set-Cookie":
				return fmt.Errorf("%s: unsafe delivery header", name)
			}
			for _, c := range key {
				if c < 33 || c > 126 || strings.ContainsRune("()<>@,;:\\\"/[]?={}", c) {
					return fmt.Errorf("invalid header")
				}
			}
		}
	}
	seen := map[string]bool{}
	for n, s := range f.Scorers {
		key := Str(s.Data["name"])
		if seen[key] || strings.TrimSpace(s.Body) == "" {
			return fmt.Errorf("invalid scorer %s", n)
		}
		seen[key] = true
		for _, w := range List(s.Data["workers"]) {
			if f.Workers[Str(w)].Data == nil {
				return fmt.Errorf("invalid scorer worker")
			}
		}
		for _, stage := range List(s.Data["stages"]) {
			if f.Stages[Str(stage)] == nil {
				return fmt.Errorf("invalid scorer stage")
			}
		}
		pass, fail := false, false
		labels := map[string]bool{}
		for _, l := range List(s.Data["labels"]) {
			label := Obj(l)
			v := fmt.Sprint(label["value"])
			if labels[v] {
				return fmt.Errorf("duplicate label")
			}
			labels[v] = true
			score, _ := label["score"].(float64)
			threshold, _ := s.Data["passingScore"].(float64)
			if score >= threshold {
				pass = true
			} else {
				fail = true
			}
		}
		if !pass || !fail {
			return fmt.Errorf("%s: labels must bracket passingScore", n)
		}
	}
	seen = map[string]bool{}
	count := 0
	for slug, s := range f.Suites {
		key := Str(s.Data["name"])
		if seen[key] {
			return fmt.Errorf("duplicate suite")
		}
		seen[key] = true
		configs := map[string]bool{}
		for _, item := range List(s.Data["configurations"]) {
			c := Obj(item)
			name := Str(c["name"])
			if configs[name] {
				return fmt.Errorf("duplicate configuration %s", name)
			}
			configs[name] = true
			for _, override := range List(c["workers"]) {
				if f.Workers[Str(Obj(override)["worker"])].Data == nil {
					return fmt.Errorf("missing benchmark worker")
				}
			}
		}
		for _, t := range List(s.Data["tasks"]) {
			count++
			if f.Tasks[slug+"/"+Str(t)].Data == nil {
				return fmt.Errorf("unknown benchmark task")
			}
		}
	}
	if count != len(f.Tasks) {
		return fmt.Errorf("unlisted benchmark task")
	}
	return nil
}
func Targets(to any) []string {
	if s := Str(to); s != "" {
		return []string{s}
	}
	var a []string
	for _, edge := range List(to) {
		a = append(a, Str(Obj(edge)["stage"]))
	}
	return a
}
func (f *Factory) scope(bp Map, parent string, owners map[string]bool) error {
	stages := Obj(bp["stages"])
	edges := map[string][]string{"start": Targets(Obj(bp["start"])["to"])}
	for name, v := range stages {
		s := Obj(v)
		w := Str(s["worker"])
		if f.Stages[name] != nil || f.Workers[w].Data == nil || name == "start" || name == "end" || name == "foreman" || strings.Contains(name, "/") || parent != "" && w == f.Foreman {
			return fmt.Errorf("invalid or duplicate stage %q", name)
		}
		f.Stages[name] = s
		f.Parent[name] = parent
		edges[name] = Targets(s["to"])
		if s["stages"] != nil {
			if owners[w] {
				return fmt.Errorf("cyclic scope %s", name)
			}
			owners[w] = true
			if e := f.scope(s, name, owners); e != nil {
				return e
			}
			delete(owners, w)
		}
	}
	for from, targets := range edges {
		for _, dest := range targets {
			if stages[dest] == nil && (dest != "end" || from == "start") {
				return fmt.Errorf("%s: invalid edge to %s", from, dest)
			}
		}
	}
	seen := map[string]bool{}
	todo := []string{"start"}
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		if !seen[n] {
			seen[n] = true
			todo = append(todo, edges[n]...)
		}
	}
	if !seen["end"] {
		return fmt.Errorf("%s: end is unreachable", parent)
	}
	return nil
}
