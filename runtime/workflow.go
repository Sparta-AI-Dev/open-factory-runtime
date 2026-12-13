package runtime

import (
	"encoding/json"
	"errors"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"slices"
	"strings"
)

// A transition computes one pending worker call, gate or terminal state.
// It only advances the supplied in-memory cursor. The executor commits it.
type step struct {
	condition            bool
	worker, task, parent string
	choices              []string
}

func (s step) finish(r *storage.Run, answer string) error {
	if s.condition {
		switch strings.TrimSpace(answer) {
		case "open":
			r.GateOpen = true
		case "skip":
			r.GateIndex++
		default:
			return errors.New("expected open or skip for conditional gate")
		}
		return nil
	}
	if s.choices == nil {
		r.Done = true
		return nil
	}
	if !slices.Contains(s.choices, answer) {
		return errors.New("invalid transition")
	}
	advance(r, s.parent, answer)
	return nil
}
func advance(r *storage.Run, parent, next string) {
	r.Done = false
	r.GateIndex = 0
	r.GateAnswers = nil
	r.GateOpen = false
	r.Stage = next
	if next == "end" && parent != "" {
		r.Stage = parent
		r.Done = true
	}
}
func transition(fac *f.Factory, r *storage.Run) (step, error) {
	bp := f.Obj(fac.Root["blueprint"])
	for i := 0; i < 1024; i++ {
		switch r.Stage {
		case "":
			if r.Done {
				return step{}, nil
			}
			return step{worker: r.Worker}, nil
		case "end":
			return step{}, nil
		}
		var to any
		scope := bp
		parent := ""
		if r.Stage == "start" {
			to = f.Obj(bp["start"])["to"]
		} else {
			s := fac.Stages[r.Stage]
			if s == nil {
				return step{}, errors.New("missing stage")
			}
			if !r.Done {
				if s["stages"] == nil {
					return step{worker: f.Str(s["worker"]), task: f.Str(s["inputs"]) + "\n" + f.Str(s["prompt"]) + "\n" + f.Str(s["outputs"])}, nil
				}
				scope = s
				to = f.Obj(s["start"])["to"]
			} else {
				if gates := fac.Gates[r.Stage]; r.GateIndex < len(gates) {
					name := gates[r.GateIndex]
					g := f.Obj(f.Obj(s["gates"])[name])
					if when := f.Str(g["when"]); when != "" && !r.GateOpen {
						return step{condition: true, worker: f.Str(s["worker"]), task: "Evaluate this gate condition against the stage result. Return only open if true, otherwise skip. Condition: " + when}, nil
					}
					r.Gate = name
					r.Answers = f.Str(g["outputs"])
					r.GatePrompt = f.Str(g["prompt"]) + " (" + r.Answers + ")"
					return step{}, nil
				}
				parent = fac.Parent[r.Stage]
				if parent != "" {
					scope = fac.Stages[parent]
				}
				to = s["to"]
			}
		}
		next := f.Str(to)
		// Resolve exact gate predicates in order. Never let an agent override
		// a failed exact predicate or bypass an earlier free-text condition.
		if next == "" && len(r.GateAnswers) > 0 {
			var candidates []any
			for _, item := range f.List(to) {
				edge := f.Obj(item)
				key, value, ok := strings.Cut(f.Str(edge["when"]), ": ")
				if answer, known := r.GateAnswers[key]; ok && known {
					if value != answer {
						continue
					}
					if len(candidates) == 0 {
						next = f.Str(edge["stage"])
					} else {
						candidates = append(candidates, item)
					}
					break
				}
				candidates = append(candidates, item)
			}
			to = candidates
		}
		if next != "" {
			advance(r, parent, next)
			continue
		}
		targets := f.Targets(to)
		if len(targets) == 0 {
			return step{}, errors.New("empty transition")
		}
		raw, _ := json.Marshal(to)
		return step{worker: f.Str(scope["worker"]), task: "Return just the stage name for the first true condition: " + string(raw), parent: parent, choices: targets}, nil
	}
	return step{}, errors.New("transition budget exceeded")
}
func instructions(fac *f.Factory, r *storage.Run, s step) string {
	prompt := fac.Workers[s.worker].Body
	if len(r.Sources) > 0 {
		prompt += "\nRepository directories: " + strings.Join(f.Keys(r.Sources), ", ")
	}
	skills := map[string]string{}
	for _, prefix := range []string{"skills/", "workers/" + s.worker + "/skills/"} {
		for path, v := range fac.Skills {
			if strings.HasPrefix(path, prefix) {
				skills[strings.TrimPrefix(path, prefix)] = v
			}
		}
	}
	for _, k := range f.Keys(skills) {
		prompt += "\n" + skills[k]
	}
	return prompt + "\nTask: " + r.Prompt + "\n" + strings.Join(r.History, "\n") + "\n" + s.task
}
