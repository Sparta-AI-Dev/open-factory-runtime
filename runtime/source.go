package runtime

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"

	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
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

func (rt *Runtime) selectSource(p *Plan) error {
	root := rt.Factory.Root
	repos := f.List(root["repositories"])
	if len(repos) > 1 {
		return errors.New("multiple repositories are unsupported")
	}
	dir, pin := rt.Config.Repository, rt.Config.Service.Revision
	mode := "explicit"
	if dir == "" {
		switch {
		case pin != "":
			p.Source, p.Revision = "snapshot", pin
			return nil
		case len(repos) == 0:
			p.Source = "empty"
			return nil
		default:
			mode, dir = "factory", rt.factoryDir
		}
	}
	checkout, err := sourceGit(dir, "rev-parse", "--show-toplevel")
	if err != nil || checkout == "" {
		return errors.New("cannot locate Git checkout, supply --repo PATH")
	}
	if len(repos) == 1 {
		repo := f.Obj(repos[0])
		forges := f.List(root["codeForges"])
		forge := f.Str(repo["codeForge"])
		if forge == "" && len(forges) == 1 {
			forge = f.Str(forges[0])
		}
		if forge == "" || len(forges) > 0 && !slices.Contains(forges, any(forge)) {
			return errors.New("declare an enabled codeForge for the repository")
		}
		owner, name := f.Str(repo["owner"]), f.Str(repo["name"])
		origin, err := sourceGit(checkout, "config", "--local", "--get-all", "remote.origin.url")
		if err != nil || !matchesOrigin(origin, forge, owner, name) {
			return fmt.Errorf("%s checkout requires a single origin matching %s/%s/%s, supply a matching --repo PATH", mode, forge, owner, name)
		}
		p.Repository = forge + "/" + owner + "/" + name
	}
	rev, err := revision(checkout)
	if err != nil {
		return errors.New("cannot resolve repository HEAD")
	}
	if pin != "" && rev != pin {
		return errors.New("configured revision differs from repository")
	}
	p.Source, p.Checkout, p.Revision = mode, checkout, rev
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
