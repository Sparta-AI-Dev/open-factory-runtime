package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

var (
	ErrPublishUnavailable = errors.New("publication unavailable")
	ErrAlreadyPublished   = errors.New("run already published")
)

type PublishOptions struct {
	Title, Body, Base string
	Draft             *bool
}

func defaultTitle(r *storage.Run) string {
	line := strings.TrimSpace(strings.SplitN(r.Prompt, "\n", 2)[0])
	if line == "" {
		return "OFR changes for " + r.ID
	}
	if len(line) > 72 {
		line = strings.TrimSpace(line[:72])
	}
	return line
}

func defaultBody(r *storage.Run) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Automated pull request published by Open Factory Runtime.\n\n")
	fmt.Fprintf(&b, "- Run ID: `%s`\n", r.ID)
	fmt.Fprintf(&b, "- Factory: `%s`\n", r.Factory)
	if r.Repository != "" {
		fmt.Fprintf(&b, "- Repository: `%s`\n", r.Repository)
	}
	if r.Revision != "" {
		fmt.Fprintf(&b, "- Base revision: `%s`\n", r.Revision)
	}
	return b.String()
}

func (rt *Runtime) loadSourcePack(ctx context.Context, r *storage.Run) ([]byte, error) {
	if r.SourceRef != "" {
		return rt.Store.Read(ctx, "source", r.SourceRef)
	}
	if rt.Plan.Checkout == "" {
		return nil, errors.New("verified source snapshot required for publication")
	}
	return checkoutPack(ctx, rt.Plan.Checkout, r.Revision)
}

// Publish loads a completed standalone run and publishes its verified patch through the authorized forge.
func (rt *Runtime) Publish(ctx context.Context, id string, opts PublishOptions, w *storage.Write) (*storage.Publication, error) {
	if err := rt.Ready(); err != nil {
		return nil, err
	}
	if err := rt.Open(false); err != nil {
		return nil, err
	}
	r, err := rt.Store.Get(id)
	if err != nil {
		return nil, err
	}
	return rt.PublishRun(ctx, r, opts, w)
}

// PublishRun verifies run state, approval policy, and SHA-256 artifacts before publishing a pull request.
func (rt *Runtime) PublishRun(ctx context.Context, r *storage.Run, opts PublishOptions, w *storage.Write) (*storage.Publication, error) {
	if err := rt.Ready(); err != nil {
		return nil, err
	}
	if r.Publication != nil {
		return nil, fmt.Errorf("%w: %w", storage.Conflict, ErrAlreadyPublished)
	}
	if r.Status != "completed" {
		return nil, fmt.Errorf("%w: run must be completed before publishing (status %s)", storage.Conflict, r.Status)
	}
	if len(r.Sources) > 0 {
		return nil, fmt.Errorf("%w: publish requires a single repository patch", ErrPublishUnavailable)
	}
	if r.PatchRef == "" {
		return nil, fmt.Errorf("%w: run has no verified patch", ErrPublishUnavailable)
	}
	repo := rt.Plan.repo
	if r.Repository == "" || r.Repository != rt.Plan.Repository {
		return nil, fmt.Errorf("%w: run repository must match the current declaration", ErrPublishUnavailable)
	}
	fg, fc, err := rt.authorizedForge(repo, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPublishUnavailable, err)
	}
	if fc.Publish.RequireApproval && !r.Approved {
		return nil, fmt.Errorf("%w: publication requires a recorded human approval", ErrPublishUnavailable)
	}
	policyDraft := fc.Publish.Draft == nil || *fc.Publish.Draft
	draft := policyDraft
	if opts.Draft != nil {
		if policyDraft && !*opts.Draft {
			return nil, fmt.Errorf("%w: operator policy requires draft pull requests", ErrPublishUnavailable)
		}
		draft = *opts.Draft
	}
	baseRef := strings.TrimSpace(opts.Base)
	if baseRef == "" {
		baseRef = r.BaseRef
	}
	if baseRef == "" {
		baseRef = fc.DefaultBranch
	}
	if baseRef == "" {
		return nil, fmt.Errorf("%w: base branch required for publication", ErrPublishUnavailable)
	}
	prefix, err := branchPrefix(fc.Publish)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPublishUnavailable, err)
	}
	headBranch := prefix + r.ID
	if headBranch == baseRef {
		return nil, fmt.Errorf("%w: refusing to push to base branch %s", ErrPublishUnavailable, baseRef)
	}
	if r.Revision == "" {
		return nil, fmt.Errorf("%w: run has no base revision", ErrPublishUnavailable)
	}
	patch, err := rt.Store.Read(ctx, r.ID, r.PatchRef)
	if err != nil {
		return nil, fmt.Errorf("verify patch artifact: %w", err)
	}
	if len(patch) == 0 {
		return nil, fmt.Errorf("%w: verified patch is empty", ErrPublishUnavailable)
	}
	pack, err := rt.loadSourcePack(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("verify source snapshot: %w", err)
	}
	if err = rt.Store.Alive(); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = defaultTitle(r)
	}
	body := strings.TrimSpace(opts.Body)
	if body == "" {
		body = defaultBody(r)
	}
	pub, err := fg.Publish(ctx, plugin.PublishRequest{
		Repository:   r.Repository,
		Forge:        repo.Forge,
		Owner:        repo.Owner,
		Name:         repo.Name,
		BaseRef:      baseRef,
		BaseRevision: r.Revision,
		HeadBranch:   headBranch,
		Title:        title,
		Body:         body,
		Draft:        draft,
		RunID:        r.ID,
		Patch:        patch,
		SourcePack:   pack,
	})
	if err != nil {
		return nil, err
	}
	if w == nil {
		w = &storage.Write{Actor: "standalone"}
	}
	w.Decision = "publish:" + pub.URL
	r.Publication = &pub
	r.Write = w
	if err = rt.Store.Save(r, "completed", ""); err != nil {
		return nil, err
	}
	return &pub, nil
}
