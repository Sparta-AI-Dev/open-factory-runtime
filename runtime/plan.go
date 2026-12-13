// Package runtime executes one-shot and event-driven OFS jobs.
package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/agents"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/runners"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"go.yaml.in/yaml/v3"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type Principal struct {
	Token       string
	Permissions []string
}
type Service struct {
	Deployment, Revision string
	Replaceable          bool
	Clients              map[string]Principal
	GateHours            int `yaml:"gateHours"`
}
type PublishPolicy struct {
	Enabled         bool   `yaml:"enabled"`
	Draft           *bool  `yaml:"draft"`
	BranchPrefix    string `yaml:"branchPrefix"`
	RequireApproval bool   `yaml:"requireApproval"`
}
type ForgeConfig struct {
	Token         string        `yaml:"token"`
	Allow         []string      `yaml:"allow"`
	BaseURL       string        `yaml:"baseUrl"`
	GitURL        string        `yaml:"gitUrl"`
	DefaultBranch string        `yaml:"defaultBranch"`
	Publish       PublishPolicy `yaml:"publish"`
}
type Config struct {
	Service                            Service
	AgentCore                          struct{ ARN, Region, Qualifier string } `yaml:"agentCore"`
	Agent, Override, Repository, Image string
	Trusted                            bool
	Agents                             map[string]struct{ Command, Credential string }
	Forges                             map[string]ForgeConfig `yaml:"forges"`
	Storage                            struct{ State, Artifacts storage.Config }
}
type Runtime struct {
	source     string
	factoryDir string
	mu         sync.Mutex
	Factory    *f.Factory
	Config     Config
	Store      *storage.Store
	Plan       Plan
	Agents     map[string]plugin.Agent
	Forges     map[string]plugin.Forge
	Artifacts  plugin.ArtifactStore
	Secrets    plugin.Secrets
}
type Environment struct{}

func (Environment) Lookup(name string) (string, bool) { return os.LookupEnv(name) }

type RepositoryPlan struct {
	spec       plugin.RepoSpec
	Repository string
	Deferred   bool `json:",omitempty"`
}

type Plan struct {
	Repositories              []RepositoryPlan `json:",omitempty"`
	repo                      plugin.RepoSpec
	Factory, Digest, Revision string
	Source                    string
	Checkout                  string `json:",omitempty"`
	Repository                string `json:",omitempty"`
	Publish                   bool   `json:",omitempty"`
	Image                     string `json:",omitempty"`
	Workers                   map[string]string
	Warnings                  []string `json:",omitempty"`
	Blocked                   []string
}

func ReadConfig(path string) (Config, error) {
	var cfg Config
	file, e := os.Open(path)
	if e != nil {
		return cfg, e
	}
	defer file.Close()
	d := yaml.NewDecoder(file)
	d.KnownFields(true)
	e = d.Decode(&cfg)
	return cfg, e
}
func New(dir string, cfg Config) (*Runtime, error) {
	fac, e := f.Load(dir)
	if e != nil {
		return nil, e
	}
	// A .factory directory holds only the definition. Standalone projects
	// with factory.yaml at their root keep their own local state there.
	project := filepath.Clean(dir)
	if abs, err := filepath.Abs(project); err != nil {
		return nil, err
	} else if filepath.Base(abs) == ".factory" {
		project = filepath.Join(project, "..")
	}
	if cfg.Storage.State.Path == "" {
		cfg.Storage.State.Path = filepath.Join(project, ".runtime/runtime.db")
	}
	if cfg.Storage.Artifacts.Path == "" {
		cfg.Storage.Artifacts.Path = filepath.Join(project, ".runtime/artifacts")
	}
	if cfg.Storage.State.Type == "memory" && cfg.Storage.Artifacts.Type == "" {
		cfg.Storage.Artifacts.Type = "memory"
	}
	rt := &Runtime{factoryDir: dir, Factory: fac, Config: cfg, Agents: map[string]plugin.Agent{}, Forges: map[string]plugin.Forge{}, Secrets: Environment{}}
	rt.Check()
	return rt, nil
}
func (rt *Runtime) Open(init bool) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.Store != nil {
		return nil
	}
	state, art := rt.Config.Storage.State, rt.Config.Storage.Artifacts
	service := rt.Config.Service.Deployment
	if service != "" && !init {
		return fmt.Errorf("service state requires ofr start or authorized storage administration")
	}
	s, e := storage.Open(state, art, rt.Factory.Name, init)
	if e == nil {
		rt.Store = s
		if rt.Artifacts == nil {
			rt.Artifacts = s
		}
	}
	return e
}
func (rt *Runtime) Close() {
	if rt.Store != nil {
		rt.Store.Close()
	}
}
func (rt *Runtime) Check() Plan {
	fac := rt.Factory
	p := Plan{Factory: fac.Name, Image: rt.Config.Image, Workers: map[string]string{}}
	if rt.Config.Service.Deployment != "" && rt.Config.Image != "" {
		p.Warnings = append(p.Warnings, "Service Docker workers have no network access. Agents requiring remote model APIs cannot run in this configuration.")
	}
	block := func(e string) { p.Blocked = append(p.Blocked, e) }
	if _, e := exec.LookPath("git"); e != nil {
		block("Git required")
	}
	switch rt.Config.Storage.State.Type {
	case "", "memory", "sqlite":
	case "postgres":
		if os.Getenv(rt.Config.Storage.State.ConnectionString.Env) == "" {
			block("database credentials unavailable")
		}
	default:
		block("unknown state store")
	}
	art := rt.Config.Storage.Artifacts
	switch art.Type {
	case "", "filesystem", "memory":
	case "azure-blob", "gcs", "s3":
		tool := map[string]string{"azure-blob": "az", "gcs": "gcloud", "s3": "aws"}[art.Type]
		if _, e := exec.LookPath(tool); e != nil {
			block("missing " + tool)
		}
		if art.Type == "azure-blob" && (art.Account == "" || art.Container == "") || art.Type != "azure-blob" && art.Bucket == "" {
			block("missing artifact destination")
		}
	default:
		block("unknown artifact store")
	}
	if err := rt.selectSource(&p); err != nil {
		block(err.Error())
	}
	if fac.Root["cloudProviders"] != nil || fac.Root["integrations"] != nil {
		block("unavailable cloud or integration bindings")
	}
	for _, n := range f.Keys(fac.Workers) {
		b, e := rt.binding(n, "")
		p.Workers[n] = b.name
		if e != nil {
			block(n + ": " + e.Error())
		}
	}
	for _, n := range f.Keys(fac.Automations) {
		a := fac.Automations[n].Data
		if a["stage"] == nil && a["enabled"] != false {
			w := f.Str(a["worker"])
			if w == "" {
				w = fac.Foreman
			}
			if _, e := rt.binding(w, n); e != nil {
				block(n + ": " + e.Error())
			}
		}
	}
	for _, n := range f.Keys(fac.Webhooks) {
		h := fac.Webhooks[n].Data
		if h["enabled"] == false {
			continue
		}
		if h["authMode"] == "signature" && h["signatureScheme"] != "github" {
			block("unsupported signature scheme on " + n)
		}
	}
	if (rt.Config.Storage.State.Type == "memory" || art.Type == "memory") && hasGates(fac) {
		block("human gates require durable storage")
	}
	if p.Source == "forge" && art.Type == "memory" {
		block("forge source requires persistent artifact storage")
	}
	// Paths and storage credentials may differ across otherwise identical job hosts.
	execution := rt.Config
	execution.Repository = ""
	execution.Storage.State = storage.Config{}
	execution.Storage.Artifacts = storage.Config{}
	b, _ := json.Marshal([]any{fac.Digest, p.Revision, execution, p.Workers})
	p.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(b))
	rt.Plan = p
	return p
}

type binding struct {
	name, model string
	agent       plugin.Agent
	env         map[string]string
}

func (rt *Runtime) binding(worker, automation string) (binding, error) {
	fac, c := rt.Factory, rt.Config
	b := binding{env: map[string]string{}}
	if fac.Workers[worker].Data == nil {
		return b, fmt.Errorf("unknown worker %q", worker)
	}
	m := f.Resolve(fac.Root, f.Obj(fac.Root["workerDefaults"]), fac.Workers[worker].Data, fac.Automations[automation].Data)
	h := f.Obj(m["harness"])
	b.name = f.Str(h["type"])
	b.model = f.Str(h["model"])
	if b.name == "" {
		b.name = c.Agent
		if h == nil {
			b.model = f.Str(m["model"])
		}
	}
	if c.Override != "" && c.Override != b.name {
		if b.model != "" || h["auth"] != nil {
			return b, fmt.Errorf("refusing override of pinned model or auth")
		}
		b.name = c.Override
	}
	if b.name == "" {
		return b, fmt.Errorf("no default agent configured")
	}
	if (h["reasoningLevel"] != nil && h["reasoningLevel"] != "") || len(f.Obj(m["mcpServers"])) > 0 {
		return b, fmt.Errorf("unsupported reasoning or MCP configuration")
	}
	if c.AgentCore.ARN != "" {
		if c.Image != "" || c.Trusted || m["runner"] != nil || m["networkPolicy"] != nil || len(f.List(m["secrets"])) > 0 || h["auth"] != nil || c.AgentCore.Region == "" || c.AgentCore.Qualifier == "" {
			return b, fmt.Errorf("AgentCore requires region, qualifier and worker-owned credentials and isolation")
		}
		if _, e := exec.LookPath("aws"); e != nil {
			return b, fmt.Errorf("AWS CLI required")
		}
		return b, nil
	}
	image := c.Image
	if name := f.Str(m["runner"]); name != "" {
		d := fac.Runners[name].Data
		p := f.Obj(d["platform"])
		l := f.Obj(p["linux"])
		if image == "" || l["dockerImage"] != image || len(l) > 1 || p["arch"] != nil || len(p) > 2 || len(f.List(d["setupCommands"])) > 0 || d["instanceShape"] != nil || d["capabilities"] != nil {
			return b, fmt.Errorf("runner %q requires a matching trusted Docker image and supported capabilities", name)
		}
	}
	if m["networkPolicy"] != nil && (image == "" || len(f.Obj(m["networkPolicy"])) != 0) {
		return b, fmt.Errorf("cannot enforce requested network policy")
	}
	program, known := agents.Programs[b.name]
	a := c.Agents[b.name]
	if a.Command != "" {
		program = a.Command
	}
	b.agent = rt.Agents[b.name]
	if b.agent != nil && image != "" {
		return b, fmt.Errorf("in-process adapters cannot run in Docker")
	}
	if c.Service.Deployment != "" && (b.agent != nil || c.Trusted || image == "" && b.name != "mock") {
		return b, fmt.Errorf("service requires an isolated worker")
	}
	if b.agent == nil && !known && program == "" {
		return b, fmt.Errorf("unregistered harness %s", b.name)
	}
	var runner plugin.Runner = runners.Local{}
	if image != "" {
		if strings.HasPrefix(image, "-") {
			return b, fmt.Errorf("invalid runner image")
		}
		if b.name == "mock" {
			program = "cat"
		}
		runner = runners.Docker{Image: image, Offline: m["networkPolicy"] != nil || c.Service.Deployment != ""}
		if _, e := exec.LookPath("docker"); e != nil {
			return b, e
		}
	} else if b.name == "mock" {
		program = ""
	} else if b.agent == nil {
		if !c.Trusted {
			return b, fmt.Errorf("choose --image for Docker or --trusted for local execution")
		}
		if _, e := exec.LookPath(program); e != nil {
			return b, e
		}
	}
	if b.agent == nil {
		b.agent = agents.Adapter{Name: b.name, Program: program, Runner: runner}
	}
	key := a.Credential
	if key == "" {
		key = agents.Credentials[b.name]
	}
	auth := f.Obj(h["auth"])
	for _, item := range f.List(m["secrets"]) {
		name := f.Str(item)
		value, err := rt.workerSecret(name)
		if err != nil {
			return b, err
		}
		b.env[name] = value
	}
	if key != "" && rt.controllerCredential(key) {
		return b, fmt.Errorf("controller credential %s cannot authenticate a worker", key)
	}
	if auth["source"] == "secret" {
		if key == "" {
			return b, fmt.Errorf("no credential variable for %s", b.name)
		}
		name := f.Str(auth["secretName"])
		if b.env[key] != "" && name != key {
			return b, fmt.Errorf("conflicting secret for %s", key)
		}
		value, err := rt.workerSecret(name)
		if err != nil {
			return b, err
		}
		b.env[key] = value
	} else if key != "" && b.env[key] == "" {
		if v, ok := rt.Secrets.Lookup(key); ok && v != "" {
			b.env[key] = v
		} else if auth != nil || image != "" {
			return b, fmt.Errorf("missing %s", key)
		}
	}
	return b, nil
}
func (rt *Runtime) Ready() error {
	if len(rt.Plan.Blocked) > 0 {
		return fmt.Errorf("OFR200: %s", strings.Join(rt.Plan.Blocked, "; "))
	}
	return nil
}
