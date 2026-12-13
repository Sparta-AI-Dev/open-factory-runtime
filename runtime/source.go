package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"

	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/forges"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

// Keep discovery independent of the caller's Git directory and URL rewrites.
func sourceGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	b, err := cmd.Output()
	return strings.TrimSuffix(string(b), "\n"), err
}

func revision(repo string) (string, error) {
	return sourceGit(repo, "rev-parse", "--verify", "HEAD^{commit}")
}

func localBranch(repo string) string {
	if repo == "" {
		return ""
	}
	b, err := sourceGit(repo, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(b)
}

func declaredRepo(root f.Map) (plugin.RepoSpec, error) {
	repos := f.List(root["repositories"])
	if len(repos) == 0 {
		return plugin.RepoSpec{}, nil
	}
	if len(repos) > 1 {
		return plugin.RepoSpec{}, errors.New("multiple repositories are unsupported")
	}
	repo := f.Obj(repos[0])
	enabledForges := f.List(root["codeForges"])
	forge := f.Str(repo["codeForge"])
	if forge == "" && len(enabledForges) == 1 {
		forge = f.Str(enabledForges[0])
	}
	if forge == "" || len(enabledForges) > 0 && !slices.Contains(enabledForges, any(forge)) {
		return plugin.RepoSpec{}, errors.New("declare an enabled codeForge for the repository")
	}
	return forges.Canonical(plugin.RepoSpec{Forge: forge, Owner: f.Str(repo["owner"]), Name: f.Str(repo["name"])})
}

func branchPrefix(p PublishPolicy) (string, error) {
	prefix := p.BranchPrefix
	if prefix == "" {
		prefix = "ofr/"
	}
	if !forges.ValidRef(prefix) {
		return "", errors.New("invalid publish.branchPrefix")
	}
	return prefix, nil
}

func lookupForge(cfg Config, custom map[string]plugin.Forge, secrets plugin.Secrets, name string) (plugin.Forge, ForgeConfig, error) {
	fc := cfg.Forges[name]
	if fg := custom[name]; fg != nil {
		return fg, fc, nil
	}
	if _, ok := cfg.Forges[name]; !ok {
		return nil, fc, fmt.Errorf("forge %q is not configured", name)
	}
	token := ""
	if fc.Token != "" {
		v, ok := secrets.Lookup(fc.Token)
		if !ok || v == "" {
			return nil, fc, fmt.Errorf("missing %s", fc.Token)
		}
		token = v
	}
	switch name {
	case "github":
		g := forges.GitHub{
			Token:         token,
			BaseURL:       fc.BaseURL,
			GitURL:        fc.GitURL,
			DefaultBranch: fc.DefaultBranch,
			Allow:         fc.Allow,
		}
		if err := g.Validate(); err != nil {
			return nil, fc, err
		}
		return g, fc, nil
	default:
		return nil, fc, fmt.Errorf("unsupported forge %q", name)
	}
}

func resolveAuthorizedForge(cfg Config, custom map[string]plugin.Forge, secrets plugin.Secrets, repo plugin.RepoSpec, publish bool) (plugin.Forge, ForgeConfig, error) {
	fg, fc, err := lookupForge(cfg, custom, secrets, repo.Forge)
	if err != nil {
		return nil, fc, err
	}
	if !forges.Allowed(repo.Forge, repo.Owner, repo.Name, fc.Allow) {
		return nil, fc, fmt.Errorf("repository %s is not authorized by forge allowlist", repo.ID())
	}
	if publish {
		if !fc.Publish.Enabled {
			return nil, fc, errors.New("forge publication is not enabled")
		}
		if _, err = branchPrefix(fc.Publish); err != nil {
			return nil, fc, err
		}
		if custom[repo.Forge] == nil && fc.Token == "" {
			return nil, fc, errors.New("forge token required for publication")
		}
	}
	return fg, fc, nil
}

func (rt *Runtime) authorizedForge(repo plugin.RepoSpec, publish bool) (plugin.Forge, ForgeConfig, error) {
	return resolveAuthorizedForge(rt.Config, rt.Forges, rt.Secrets, repo, publish)
}

func (rt *Runtime) selectSource(p *Plan) error {
	repo, err := declaredRepo(rt.Factory.Root)
	if err != nil {
		return err
	}
	if rt.boundRepo.Forge != "" {
		if repo.Forge != "" && repo.ID() != rt.boundRepo.ID() {
			return fmt.Errorf("factory repository %s does not match registered repository %s", repo.ID(), rt.boundRepo.ID())
		}
		repo = rt.boundRepo
	}
	dir, pin := rt.Config.Repository, rt.Config.Service.Revision
	fc, configured := rt.Config.Forges[repo.Forge]
	if !configured && rt.Forges[repo.Forge] != nil {
		configured = true
	}
	if repo.Forge != "" {
		p.repo = repo
		p.Repository = repo.ID()
	}
	switch {
	case dir != "":
		err = selectCheckout(p, dir, "explicit", repo)
	case pin != "":
		p.Source, p.Revision = "snapshot", pin
	case repo.Forge == "":
		p.Source = "empty"
		return nil
	case configured && rt.Config.Service.Deployment != "":
		p.Source = "forge"
	default:
		err = selectCheckout(p, rt.factoryDir, "factory", repo)
		if err != nil && configured {
			p.Source, err = "forge", nil
		}
	}
	if err != nil {
		return err
	}
	if pin != "" && p.Revision != pin {
		return errors.New("configured revision differs from repository")
	}
	if p.Source == "forge" || repo.Forge != "" && fc.Publish.Enabled {
		if _, _, err = rt.authorizedForge(repo, fc.Publish.Enabled); err != nil {
			return err
		}
		p.Publish = fc.Publish.Enabled
	}
	return nil
}

func selectCheckout(p *Plan, dir, mode string, repo plugin.RepoSpec) error {
	checkout, err := sourceGit(dir, "rev-parse", "--show-toplevel")
	if err != nil || checkout == "" {
		return errors.New("cannot locate Git checkout, supply --repo PATH")
	}
	if repo.Forge != "" {
		origin, err := sourceGit(checkout, "config", "--local", "--get-all", "remote.origin.url")
		if err != nil || !matchesOrigin(origin, repo.Forge, repo.Owner, repo.Name) {
			return fmt.Errorf("%s checkout requires a single origin matching %s, supply a matching --repo PATH", mode, repo.ID())
		}
	}
	rev, err := revision(checkout)
	if err != nil {
		return errors.New("cannot resolve repository HEAD")
	}
	p.Source, p.Checkout, p.Revision = mode, checkout, rev
	return nil
}

func (rt *Runtime) fetchSource(ctx context.Context, r *storage.Run, ref string) error {
	repo := rt.Plan.repo
	fg, _, err := rt.authorizedForge(repo, false)
	if err != nil {
		return err
	}
	repo.Ref = ref
	snap, err := fg.Fetch(ctx, repo)
	if err != nil {
		return fmt.Errorf("fetch repository: %w", err)
	}
	if snap.Repository != r.Repository {
		return errors.New("forge returned a different repository")
	}
	r.Revision, r.BaseRef = snap.Revision, snap.Ref
	r.SourceRef, err = rt.saveSource(ctx, snap.Revision, snap.Pack)
	return err
}

func matchesOrigin(raw, forge, owner, name string) bool {
	if strings.ContainsAny(raw, "\r\n?#\\") || strings.Contains(name, "/") {
		return false
	}
	// Git's scp-style SSH syntax uses a colon before the namespace.
	if !strings.Contains(raw, "://") {
		host, path, ok := strings.Cut(raw, ":")
		if !ok || strings.Contains(host, "/") {
			return false
		}
		raw = "ssh://" + host + "/" + path
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "ssh") || u.RawPath != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	path := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), ".git")
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	want := owner + "/" + name
	switch forge {
	case "github":
		return host == "github.com" && strings.EqualFold(path, want)
	case "gitlab":
		return host == "gitlab.com" && path == want
	case "bitbucket":
		return host == "bitbucket.org" && path == want
	case "azure-devops":
		return host == "dev.azure.com" && path == owner+"/_git/"+name || host == "ssh.dev.azure.com" && path == "v3/"+want
	default:
		return false
	}
}
