// Package forges implements controller-side source fetching and safe PR publication.
// Forge credentials remain strictly in the controller and are never passed to workers.
package forges

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
)

// Supported lists the built-in forge adapter identifiers.
var Supported = []string{"github"}

var defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}

// Canonical normalizes a repository identity (lowercasing forge, and owner/name for GitHub).
func Canonical(spec plugin.RepoSpec) (plugin.RepoSpec, error) {
	spec.Forge = strings.ToLower(strings.TrimSpace(spec.Forge))
	spec.Owner = strings.TrimSpace(spec.Owner)
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Ref = strings.TrimSpace(spec.Ref)
	if spec.Forge == "" || !validOwner(spec.Owner) || !validName(spec.Name) {
		return plugin.RepoSpec{}, errors.New("invalid repository identity")
	}
	if spec.Forge == "github" {
		spec.Owner = strings.ToLower(spec.Owner)
		spec.Name = strings.ToLower(spec.Name)
	}
	return spec, nil
}

// ParseRepo parses and canonicalizes a "<forge>/<owner>/<name>" repository identifier.
func ParseRepo(id string) (plugin.RepoSpec, error) {
	parts := strings.Split(strings.TrimSpace(id), "/")
	if len(parts) < 3 {
		return plugin.RepoSpec{}, errors.New("invalid repository identity")
	}
	return Canonical(plugin.RepoSpec{
		Forge: parts[0],
		Owner: strings.Join(parts[1:len(parts)-1], "/"),
		Name:  parts[len(parts)-1],
	})
}

// Allowed reports whether owner/name is authorized by the operator allowlist.
// An empty allowlist denies every repository (fail-closed).
func Allowed(forge, owner, name string, allow []string) bool {
	if !validOwner(owner) || !validName(name) || len(allow) == 0 {
		return false
	}
	target := owner + "/" + name
	fold := strings.EqualFold(forge, "github")
	for _, entry := range allow {
		entry = strings.TrimSpace(entry)
		if entry == "" || strings.ContainsAny(entry, " \t\r\n?#\\") {
			continue
		}
		if strings.HasSuffix(entry, "/*") {
			prefix := strings.TrimSuffix(entry, "/*")
			if !validOwner(prefix) {
				continue
			}
			if fold && strings.EqualFold(owner, prefix) || !fold && owner == prefix {
				return true
			}
			continue
		}
		if fold && strings.EqualFold(target, entry) || !fold && target == entry {
			return true
		}
	}
	return false
}

func validOwner(owner string) bool {
	if owner == "" || strings.ContainsAny(owner, " \t\r\n?#\\") || strings.HasPrefix(owner, "-") {
		return false
	}
	for _, part := range strings.Split(owner, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, "/ \t\r\n?#\\")
}

// ValidRef reports whether ref is safe to pass as a Git ref or branch prefix.
func ValidRef(ref string) bool {
	if ref == "" {
		return true
	}
	return !strings.HasPrefix(ref, "-") && !strings.ContainsAny(ref, " \t\r\n\\~^:?*[") && !strings.Contains(ref, "..")
}

// ValidBranch reports whether ref is empty or a bare branch name (never refs/* or a raw commit SHA).
func ValidBranch(ref string) bool {
	if ref == "" {
		return true
	}
	if !ValidRef(ref) || strings.HasPrefix(ref, "refs/") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || ValidCommit(ref) {
		return false
	}
	return true
}

// ValidCommit reports whether rev is a full lowercase SHA-1 or SHA-256 Git commit ID.
func ValidCommit(rev string) bool {
	return (len(rev) == 40 || len(rev) == 64) && strings.Trim(rev, "0123456789abcdef") == ""
}

func validURL(raw, field string, allowFile bool) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.User != nil {
		return fmt.Errorf("forge %s must be a URL without embedded credentials", field)
	}
	switch u.Scheme {
	case "https":
		if u.Host == "" {
			return fmt.Errorf("forge %s requires a host", field)
		}
		return nil
	case "http":
		h := strings.ToLower(u.Hostname())
		if h == "127.0.0.1" || h == "localhost" || h == "::1" {
			return nil
		}
		return fmt.Errorf("non-loopback forge %s requires https", field)
	case "file":
		if !allowFile {
			return fmt.Errorf("unsupported forge %s scheme", field)
		}
		if u.Path == "" {
			return fmt.Errorf("file %s requires a path", field)
		}
		return nil
	default:
		return fmt.Errorf("unsupported forge %s scheme", field)
	}
}

// GitHub implements controller-side Git fetch and pull request publication for GitHub.
type GitHub struct {
	Token         string
	BaseURL       string
	GitURL        string
	DefaultBranch string
	Allow         []string
	Client        *http.Client
}

// Validate checks static operator configuration without contacting the forge.
func (g GitHub) Validate() error {
	if err := validURL(g.BaseURL, "baseUrl", false); err != nil {
		return err
	}
	if err := validURL(g.GitURL, "gitUrl", true); err != nil {
		return err
	}
	if !ValidBranch(g.DefaultBranch) {
		return errors.New("invalid forge defaultBranch")
	}
	return nil
}

func (g GitHub) checkRepo(spec plugin.RepoSpec) (plugin.RepoSpec, error) {
	c, err := Canonical(spec)
	if err != nil {
		return c, err
	}
	if c.Forge != "github" {
		return c, fmt.Errorf("unsupported forge %q", c.Forge)
	}
	if err = g.Validate(); err != nil {
		return c, err
	}
	if !Allowed(c.Forge, c.Owner, c.Name, g.Allow) {
		return c, fmt.Errorf("repository %s/%s/%s is not authorized by forge allowlist", c.Forge, c.Owner, c.Name)
	}
	return c, nil
}

func (g GitHub) apiBase() string {
	if g.BaseURL != "" {
		return strings.TrimRight(g.BaseURL, "/")
	}
	return "https://api.github.com"
}

func (g GitHub) repoURL(owner, name string) string {
	base := "https://github.com"
	if g.GitURL != "" {
		base = strings.TrimRight(g.GitURL, "/")
	}
	return base + "/" + owner + "/" + name + ".git"
}

func (g GitHub) httpClient() *http.Client {
	if g.Client != nil {
		return g.Client
	}
	return defaultHTTPClient
}

func scrub(s, token string) string {
	if token == "" {
		return s
	}
	s = strings.ReplaceAll(s, token, "[redacted]")
	enc := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return strings.ReplaceAll(s, enc, "[redacted]")
}

func (g GitHub) git(ctx context.Context, dir, remoteURL string, stdin []byte, args ...string) ([]byte, error) {
	full := append([]string{"-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	}
	if g.Token != "" && (strings.HasPrefix(remoteURL, "https://") || strings.HasPrefix(remoteURL, "http://")) {
		if u, err := url.Parse(remoteURL); err == nil && u.Host != "" {
			origin := u.Scheme + "://" + u.Host
			auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + g.Token))
			env = append(env,
				"GIT_CONFIG_COUNT=1",
				"GIT_CONFIG_KEY_0=http."+origin+".extraHeader",
				"GIT_CONFIG_VALUE_0=Authorization: Basic "+auth,
			)
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(scrub(stderr.String(), g.Token))
		if msg != "" {
			return nil, fmt.Errorf("git %s: %s", args[0], msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

func (g GitHub) resolveHeadBranch(ctx context.Context, dir, remoteURL string) (string, error) {
	out, err := g.git(ctx, dir, remoteURL, nil, "ls-remote", "--symref", remoteURL, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "ref: ") {
			fields := strings.Fields(strings.TrimPrefix(line, "ref: "))
			if len(fields) >= 2 && fields[1] == "HEAD" && strings.HasPrefix(fields[0], "refs/heads/") {
				return strings.TrimPrefix(fields[0], "refs/heads/"), nil
			}
		}
	}
	return "", nil
}

// Fetch resolves a declared repository to an immutable commit SHA and self-contained Git pack.
func (g GitHub) Fetch(ctx context.Context, spec plugin.RepoSpec) (plugin.SourceSnapshot, error) {
	var snap plugin.SourceSnapshot
	c, err := g.checkRepo(spec)
	if err != nil {
		return snap, err
	}
	if !ValidRef(c.Ref) {
		return snap, errors.New("invalid repository ref")
	}
	dir, err := os.MkdirTemp("", "ofr-fetch-")
	if err != nil {
		return snap, err
	}
	defer os.RemoveAll(dir)
	if _, err = g.git(ctx, dir, "", nil, "init", "--quiet"); err != nil {
		return snap, err
	}
	remoteURL := g.repoURL(c.Owner, c.Name)
	target := c.Ref
	resolvedBranch := ""
	if target == "" {
		if g.DefaultBranch != "" {
			target = g.DefaultBranch
			resolvedBranch = g.DefaultBranch
		} else {
			b, err := g.resolveHeadBranch(ctx, dir, remoteURL)
			if err != nil {
				return snap, fmt.Errorf("resolve default branch: %w", err)
			}
			if b != "" {
				target = "refs/heads/" + b
				resolvedBranch = b
			} else {
				target = "HEAD"
			}
		}
	} else if !ValidCommit(target) {
		resolvedBranch = strings.TrimPrefix(target, "refs/heads/")
	}
	if _, err = g.git(ctx, dir, remoteURL, nil, "fetch", "--quiet", "--no-tags", "--depth=1", remoteURL, target); err != nil {
		return snap, err
	}
	rawRev, err := g.git(ctx, dir, "", nil, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return snap, err
	}
	rev := strings.TrimSpace(string(rawRev))
	if !ValidCommit(rev) {
		return snap, errors.New("fetched revision is not a valid commit ID")
	}
	pack, err := g.git(ctx, dir, "", []byte(rev+"\n"), "pack-objects", "--stdout", "--revs")
	if err != nil {
		return snap, err
	}
	if len(pack) == 0 {
		return snap, errors.New("empty source pack")
	}
	return plugin.SourceSnapshot{
		Repository: c.Forge + "/" + c.Owner + "/" + c.Name,
		Revision:   rev,
		Ref:        resolvedBranch,
		Pack:       pack,
	}, nil
}

// Publish applies a verified patch onto BaseRevision, pushes HeadBranch without force, and opens a GitHub PR.
func (g GitHub) Publish(ctx context.Context, req plugin.PublishRequest) (plugin.Publication, error) {
	var pub plugin.Publication
	c, err := g.checkRepo(req.Repo)
	if err != nil {
		return pub, err
	}
	if g.Token == "" {
		return pub, errors.New("forge token required for publication")
	}
	if !ValidCommit(req.BaseRevision) {
		return pub, errors.New("invalid base revision")
	}
	if req.BaseRef == "" || !ValidRef(req.BaseRef) {
		return pub, errors.New("invalid base branch")
	}
	if req.HeadBranch == "" || !ValidRef(req.HeadBranch) || req.HeadBranch == req.BaseRef {
		return pub, errors.New("invalid head branch")
	}
	if strings.TrimSpace(req.Title) == "" {
		return pub, errors.New("pull request title required")
	}
	if len(req.Patch) == 0 || len(req.SourcePack) == 0 {
		return pub, errors.New("verified source snapshot and patch required")
	}
	dir, err := os.MkdirTemp("", "ofr-publish-")
	if err != nil {
		return pub, err
	}
	defer os.RemoveAll(dir)
	if _, err = g.git(ctx, dir, "", nil, "init", "--quiet"); err != nil {
		return pub, err
	}
	if _, err = g.git(ctx, dir, "", nil, "check-ref-format", "--branch", req.HeadBranch); err != nil {
		return pub, errors.New("head branch is not a valid Git branch name")
	}
	if _, err = g.git(ctx, dir, "", req.SourcePack, "index-pack", "--stdin"); err != nil {
		return pub, fmt.Errorf("restore source pack: %w", err)
	}
	if _, err = g.git(ctx, dir, "", nil, "checkout", "--quiet", "-b", req.HeadBranch, req.BaseRevision); err != nil {
		return pub, fmt.Errorf("checkout base revision: %w", err)
	}
	if _, err = g.git(ctx, dir, "", req.Patch, "apply", "--index", "-"); err != nil {
		return pub, fmt.Errorf("apply verified patch: %w", err)
	}
	changed, err := g.git(ctx, dir, "", nil, "diff", "--cached", "--name-only")
	if err != nil {
		return pub, err
	}
	if len(bytes.TrimSpace(changed)) == 0 {
		return pub, errors.New("patch produces no repository changes")
	}
	commitArgs := []string{
		"-c", "user.name=Open Factory Runtime",
		"-c", "user.email=ofr@localhost",
		"commit", "--quiet",
		"-m", strings.TrimSpace(req.Title),
	}
	if req.RunID != "" {
		commitArgs = append(commitArgs, "-m", "OFR-Run-ID: "+req.RunID)
	}
	if _, err = g.git(ctx, dir, "", nil, commitArgs...); err != nil {
		return pub, err
	}
	rawHead, err := g.git(ctx, dir, "", nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return pub, err
	}
	headRev := strings.TrimSpace(string(rawHead))
	remoteURL := g.repoURL(c.Owner, c.Name)
	ref := "refs/heads/" + req.HeadBranch
	// Refuse to reuse or overwrite an existing remote branch (including identical commit SHAs).
	existing, err := g.git(ctx, dir, remoteURL, nil, "ls-remote", "--heads", remoteURL, ref)
	if err != nil {
		return pub, err
	}
	if len(bytes.TrimSpace(existing)) > 0 {
		return pub, fmt.Errorf("remote branch %s already exists", req.HeadBranch)
	}
	// Atomic create-only push: fail if the remote ref appears before push completes.
	if _, err = g.git(ctx, dir, remoteURL, nil, "push", "--quiet", "--force-with-lease="+ref+":", remoteURL, "HEAD:"+ref); err != nil {
		return pub, err
	}
	return g.createPullRequest(ctx, c, req, headRev)
}

func (g GitHub) createPullRequest(ctx context.Context, c plugin.RepoSpec, req plugin.PublishRequest, headRev string) (plugin.Publication, error) {
	var pub plugin.Publication
	payload, err := json.Marshal(map[string]any{
		"title": strings.TrimSpace(req.Title),
		"head":  req.HeadBranch,
		"base":  req.BaseRef,
		"body":  req.Body,
		"draft": req.Draft,
	})
	if err != nil {
		return pub, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls", g.apiBase(), url.PathEscape(c.Owner), url.PathEscape(c.Name))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return pub, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.Token)
	httpReq.Header.Set("Accept", "application/vnd.github+json")
	httpReq.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "open-factory-runtime")

	resp, err := g.httpClient().Do(httpReq)
	if err != nil {
		return pub, fmt.Errorf("github pull request: %s", scrub(err.Error(), g.Token))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return pub, err
	}
	if resp.StatusCode != http.StatusCreated {
		var apiErr struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &apiErr)
		if apiErr.Message != "" {
			return pub, fmt.Errorf("github pull request (%d): %s", resp.StatusCode, scrub(apiErr.Message, g.Token))
		}
		return pub, fmt.Errorf("github pull request failed with status %d", resp.StatusCode)
	}
	var created struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
		Draft   bool   `json:"draft"`
	}
	if err = json.Unmarshal(body, &created); err != nil || created.HTMLURL == "" {
		return pub, errors.New("invalid github pull request response")
	}
	return plugin.Publication{
		URL:      created.HTMLURL,
		Number:   created.Number,
		Branch:   req.HeadBranch,
		Base:     req.BaseRef,
		Revision: headRev,
		Draft:    created.Draft,
	}, nil
}
