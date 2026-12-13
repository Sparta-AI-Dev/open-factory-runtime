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

func (rt *Runtime) declarations() ([]RepositoryPlan, error) {
	var plans []RepositoryPlan
	enabled := f.List(rt.Factory.Root["codeForges"])

	for _, v := range f.List(rt.Factory.Root["repositories"]) {
		repo := f.Obj(v)
		forge := rt.Factory.RepositoryForge(repo)
		if forge == "" || len(enabled) > 0 && !slices.Contains(enabled, any(forge)) {
			return nil, errors.New("declare an enabled codeForge for the repository")
		}
		spec := plugin.RepoSpec{Forge: forge, Owner: f.Str(repo["owner"]), Name: f.Str(repo["name"])}
		id := spec.ID()
		key := strings.ToLower(id)
		for _, existing := range plans {
			other := strings.ToLower(existing.Repository)
			if strings.HasPrefix(key+"/", other+"/") || strings.HasPrefix(other+"/", key+"/") {
				return nil, fmt.Errorf("overlapping repository paths %s and %s", id, other)
			}
		}

		plans = append(plans, RepositoryPlan{spec: spec, Repository: id, Deferred: repo["deferred"] == true})
	}
	return plans, nil
}

func branchPrefix(p PublishPolicy) (string, error) {
	prefix := p.BranchPrefix
	if prefix == "" {
		prefix = "ofr/"
	}
	if strings.HasPrefix(prefix, "-") || strings.ContainsAny(prefix, " \t\r\n\\~^:?*[") || strings.Contains(prefix, "..") {
		return "", errors.New("invalid publish.branchPrefix")
	}
	return prefix, nil
}

func (rt *Runtime) forge(name string) (plugin.Forge, ForgeConfig, error) {
	fc := rt.Config.Forges[name]
	if custom := rt.Forges[name]; custom != nil {
		return custom, fc, nil
	}
	if _, ok := rt.Config.Forges[name]; !ok {
		return nil, fc, fmt.Errorf("forge %q is not configured", name)
	}
	token := ""
	if fc.Token != "" {
		v, ok := rt.Secrets.Lookup(fc.Token)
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

func (rt *Runtime) authorizedForge(repo plugin.RepoSpec, publish bool) (plugin.Forge, ForgeConfig, error) {
	fg, fc, err := rt.forge(repo.Forge)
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
		if rt.Forges[repo.Forge] == nil && fc.Token == "" {
			return nil, fc, errors.New("forge token required for publication")
		}
	}
	return fg, fc, nil
}

func (rt *Runtime) selectSource(p *Plan) error {
	repos, err := rt.declarations()
	if err != nil {
		return err
	}
	dir, pin := rt.Config.Repository, rt.Config.Service.Revision
	var repo plugin.RepoSpec
	if len(repos) > 1 || len(repos) == 1 && repos[0].Deferred {
		if dir != "" || pin != "" {
			return errors.New("multiple or deferred repositories require forge access, omit --repo and service.revision")
		}
		p.Source, p.Repositories = "forge", repos
		for _, entry := range repos {
			if strings.ContainsAny(entry.spec.Forge+entry.spec.Name, "/") || !validWorkspacePath(entry.Repository) {
				return fmt.Errorf("invalid repository path %q", entry.Repository)
			}
			if _, _, err := rt.authorizedForge(entry.spec, false); err != nil {
				return err
			}
		}
		return nil
	}
	if len(repos) == 1 {
		repo = repos[0].spec
	}
	fc, configured := rt.Config.Forges[repo.Forge]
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

func (rt *Runtime) fetchSource(ctx context.Context, repo plugin.RepoSpec) (storage.Source, string, error) {
	var src storage.Source
	fg, _, err := rt.authorizedForge(repo, false)
	if err != nil {
		return src, "", err
	}
	snap, err := fg.Fetch(ctx, repo)
	if err != nil {
		return src, "", fmt.Errorf("fetch %s: %w", repo.ID(), err)
	}
	if snap.Repository != repo.ID() {
		return src, "", errors.New("forge returned a different repository")
	}
	src.Revision = snap.Revision
	src.Ref, err = rt.saveSource(ctx, snap.Revision, snap.Pack)
	return src, snap.Ref, err
}

// A deferred repository joins the shared workspace when a worker first requests it.
func (rt *Runtime) prepareRepos(ctx context.Context, r *storage.Run, worker string) error {
	if len(rt.Plan.Repositories) == 0 {
		return nil
	}
	if r.Sources == nil {
		r.Sources = map[string]storage.Source{}
	}
	required := func(spec plugin.RepoSpec) bool {
		for _, doc := range []f.Doc{rt.Factory.Workers[worker], rt.Factory.Automations[r.Automation]} {
			for _, v := range f.List(doc.Data["requiredRepos"]) {
				if f.MatchesRepository(f.Obj(v), spec.Forge, spec.Owner, spec.Name) {
					return true
				}
			}
		}
		return false
	}
	for _, entry := range rt.Plan.Repositories {
		if _, ok := r.Sources[entry.Repository]; ok || entry.Deferred && !required(entry.spec) {
			continue
		}
		src, _, err := rt.fetchSource(ctx, entry.spec)
		if err != nil {
			return err
		}
		r.Sources[entry.Repository] = src
	}
	return nil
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
