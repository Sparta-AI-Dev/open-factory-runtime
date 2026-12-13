package runtime

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/forges"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type workspace struct{ dir, meta string }

func (w workspace) git(ctx context.Context, args ...string) ([]byte, error) {
	return w.input(ctx, nil, args...)
}
func (w workspace) input(ctx context.Context, data []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + w.meta, "--work-tree=" + w.dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Dir = w.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	out, e := cmd.Output()
	if e != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], e)
	}
	return out, nil
}
func checkout(ctx context.Context, base, repo, revision string) (workspace, error) {
	w := workspace{filepath.Join(base, "work"), filepath.Join(base, "git")}
	if e := os.Mkdir(w.dir, 0700); e != nil {
		return w, e
	}
	if _, e := w.git(ctx, "init", "--quiet"); e != nil {
		return w, e
	}
	if repo != "" {
		p, e := filepath.Abs(repo)
		if e != nil {
			return w, e
		}
		if _, e = w.git(ctx, "fetch", "--quiet", "--no-tags", "--depth=1", p, revision); e != nil {
			return w, e
		}
		if _, e = w.git(ctx, "checkout", "--quiet", "--detach", "FETCH_HEAD"); e != nil {
			return w, e
		}
	}
	return w, nil
}
func (w workspace) patch(ctx context.Context) ([]byte, error) {
	if _, e := w.git(ctx, "add", "-A"); e != nil {
		return nil, e
	}
	return w.git(ctx, "diff", "--cached", "--binary", "--no-ext-diff")
}
func (rt *Runtime) saveSource(ctx context.Context, rev string, pack []byte) (string, error) {
	if !forges.ValidCommit(rev) || len(pack) == 0 {
		return "", errors.New("invalid source revision or empty snapshot")
	}
	ref, err := rt.Store.Put(ctx, "source", "snapshot.pack", pack)
	if err != nil {
		return "", err
	}
	if _, err = rt.Store.Read(ctx, "source", ref); err != nil {
		return "", err
	}
	return ref, rt.Store.SaveSource(rev, ref)
}

func (rt *Runtime) prepareSource(ctx context.Context, create bool) error {
	rev := rt.Plan.Revision
	if rev == "" {
		return nil
	}
	if !forges.ValidCommit(rev) {
		return errors.New("pin a full lowercase Git commit ID")
	}
	err := rt.Store.DB.QueryRow("SELECT ref FROM ofr_sources WHERE revision=$1", rev).Scan(&rt.source)
	if create && errors.Is(err, sql.ErrNoRows) {
		if rt.Plan.Checkout == "" {
			return errors.New("source provisioning needs a checkout")
		}
		pack, err := checkoutPack(ctx, rt.Plan.Checkout, rev)
		if err != nil {
			return err
		}
		rt.source, err = rt.saveSource(ctx, rev, pack)
		return err
	}
	if err != nil {
		return fmt.Errorf("source requires provisioning: %w", err)
	}
	_, err = rt.Store.Read(ctx, "source", rt.source)
	return err
}
func checkoutPack(ctx context.Context, dir, rev string) ([]byte, error) {
	base, err := os.MkdirTemp("", "ofr-source-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(base)
	w, err := checkout(ctx, base, dir, rev)
	if err != nil {
		return nil, err
	}
	return w.input(ctx, []byte(rev+"\n"), "pack-objects", "--stdout", "--revs")
}

func restorePack(ctx context.Context, w workspace, rev string, pack []byte) error {
	if len(pack) == 0 {
		return nil
	}
	if _, e := w.input(ctx, pack, "index-pack", "--stdin"); e != nil {
		return e
	}
	_, e := w.git(ctx, "checkout", "--quiet", "--detach", rev)
	return e
}
func apply(ctx context.Context, w workspace, patch []byte) error {
	if len(patch) == 0 {
		return nil
	}
	_, e := w.input(ctx, patch, "apply", "--index", "-")
	return e
}
func validWorkspacePath(id string) bool {
	if !filepath.IsLocal(id) || strings.ContainsAny(id, "\\:\x00") {
		return false
	}
	for _, part := range strings.Split(id, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// Assemble a private Git index so the regular patch, resume and remote worker
// paths can operate on one tree without exposing repository metadata.
func (rt *Runtime) restoreRepos(ctx context.Context, w workspace, r *storage.Run) error {
	for _, id := range f.Keys(r.Sources) {
		src := r.Sources[id]
		if !validWorkspacePath(id) || !forges.ValidCommit(src.Revision) {
			return errors.New("invalid saved repository")
		}
		pack, err := rt.Store.Read(ctx, "source", src.Ref)
		if err != nil {
			return err
		}
		if _, err = w.input(ctx, pack, "index-pack", "--stdin"); err != nil {
			return err
		}
		if _, err = w.git(ctx, "read-tree", "--prefix="+id+"/", src.Revision+"^{tree}"); err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Join(w.dir, id), 0700); err != nil {
			return err
		}
	}
	if _, err := w.git(ctx, "-c", "user.name=OFR", "-c", "user.email=ofr@localhost", "commit", "--quiet", "--allow-empty", "-m", "Workspace baseline"); err != nil {
		return err
	}
	_, err := w.git(ctx, "checkout-index", "--all", "--index")
	return err
}

func (rt *Runtime) restore(ctx context.Context, r *storage.Run, base string) (workspace, error) {
	repo := rt.Plan.Checkout
	if r.SourceRef != "" {
		repo = ""
	}
	w, e := checkout(ctx, base, repo, r.Revision)
	if e != nil {
		return w, e
	}
	if len(r.Sources) > 0 {
		if err := rt.restoreRepos(ctx, w, r); err != nil {
			return w, err
		}
	} else if r.SourceRef != "" {
		pack, err := rt.Store.Read(ctx, "source", r.SourceRef)
		if err != nil {
			return w, err
		}
		if e = restorePack(ctx, w, r.Revision, pack); e != nil {
			return w, e
		}
	}
	if r.PatchRef != "" {
		r.Patch, e = rt.Store.Read(ctx, r.ID, r.PatchRef)
		if e != nil {
			return w, e
		}
	}
	return w, apply(ctx, w, r.Patch)
}
