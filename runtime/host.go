package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugins/forges"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
)

var (
	ErrFactoryNotFound = errors.New("factory not found")
	ErrInvalidFactory  = errors.New("invalid factory target")
)

// Host manages one or more 1:1 repository-backed factories on a shared service store.
type Host struct {
	mu        sync.RWMutex
	writeMu   sync.Mutex
	Config    Config
	Store     *storage.Store
	Agents    map[string]plugin.Agent
	Forges    map[string]plugin.Forge
	Artifacts plugin.ArtifactStore
	Secrets   plugin.Secrets

	single *Runtime
	byRepo map[string]*Runtime
	byName map[string]*Runtime
}

// SingleHost adapts a single-factory Runtime to the Host interface without copying state.
func SingleHost(rt *Runtime) *Host {
	return &Host{
		Config:    rt.Config,
		Store:     rt.Store,
		Agents:    rt.Agents,
		Forges:    rt.Forges,
		Artifacts: rt.Artifacts,
		Secrets:   rt.Secrets,
		single:    rt,
	}
}

// NewHost constructs a multi-factory service host from operator configuration.
func NewHost(cfg Config) *Host {
	return &Host{
		Config:  cfg,
		Agents:  map[string]plugin.Agent{},
		Forges:  map[string]plugin.Forge{},
		Secrets: Environment{},
		byRepo:  map[string]*Runtime{},
		byName:  map[string]*Runtime{},
	}
}

func (h *Host) IsMulti() bool    { return h.single == nil }
func (h *Host) Single() *Runtime { return h.single }

func (h *Host) Close() {
	if h.single != nil {
		h.single.Close()
		return
	}
	if h.Store != nil {
		h.Store.Close()
	}
}

func (h *Host) ServiceCheck() error {
	if h.single != nil {
		return h.single.ServiceCheck()
	}
	_, _, err := checkServiceConfig(h.Config, h.Secrets, "")
	return err
}

func (h *Host) Admin(create, readonly bool) error {
	if h.single != nil {
		return h.single.Admin(create, readonly)
	}
	if create {
		if err := h.ServiceCheck(); err != nil {
			return err
		}
	}
	s, err := storage.OpenMode(h.Config.Storage.State, h.Config.Storage.Artifacts, storage.MultiScope, h.Config.Service.Deployment, create, readonly)
	if err != nil {
		return err
	}
	h.Store = s
	if h.Artifacts == nil {
		h.Artifacts = s
	}
	return nil
}

// Provision initializes a multi-factory service store and syncs any bootstrap Config.Factories.
func (h *Host) Provision(ctx context.Context) error {
	if h.single != nil {
		return h.single.Provision(ctx)
	}
	if err := h.Admin(true, false); err != nil {
		return err
	}
	if err := h.Store.Acquire(ctx, h.Config.Storage.State); err != nil {
		return err
	}
	for _, target := range h.Config.Factories {
		if _, err := h.syncFactory(ctx, target, true, false, &storage.Write{Actor: "provision"}); err != nil {
			return fmt.Errorf("factory %s: %w", target.Repository, err)
		}
	}
	return nil
}

// PrepareService opens an existing service store, loads persisted factories, and recovers runs.
func (h *Host) PrepareService(ctx context.Context) error {
	if h.single != nil {
		if err := h.single.PrepareService(ctx); err != nil {
			return err
		}
		h.Store = h.single.Store
		h.Artifacts = h.single.Artifacts
		return nil
	}
	if err := h.ServiceCheck(); err != nil {
		return err
	}
	if err := h.Admin(false, false); err != nil {
		return err
	}
	if err := h.Store.Acquire(ctx, h.Config.Storage.State); err != nil {
		return err
	}
	if err := h.loadPersisted(); err != nil {
		return err
	}
	return recoverRuns(h.Store, func(r *storage.Run) string {
		if rt := h.ForRun(r); rt != nil {
			return rt.Plan.Digest
		}
		return ""
	})
}

func (h *Host) loadPersisted() error {
	recs, defs, err := h.Store.LoadEnabledFactories()
	if err != nil {
		return err
	}
	tokens, approver, err := checkServiceConfig(h.Config, h.Secrets, "")
	if err != nil {
		return err
	}
	byRepo := map[string]*Runtime{}
	byName := map[string]*Runtime{}
	for i, rec := range recs {
		var fac f.Factory
		if err := json.Unmarshal(defs[i], &fac); err != nil {
			return fmt.Errorf("load persisted factory %s: %w", rec.Repository, err)
		}
		rt, err := h.buildRuntime(&fac, rec.Repository)
		if err != nil {
			return fmt.Errorf("load persisted factory %s: %w", rec.Repository, err)
		}
		if err := checkFactoryService(rt, tokens, approver); err != nil {
			return fmt.Errorf("factory %s invalid under current config: %w", rec.Repository, err)
		}
		byRepo[rec.Repository] = rt
		byName[rec.Factory] = rt
	}
	h.mu.Lock()
	h.byRepo, h.byName = byRepo, byName
	h.mu.Unlock()
	return nil
}

func (h *Host) buildRuntime(fac *f.Factory, repoID string) (*Runtime, error) {
	spec, err := forges.ParseRepo(repoID)
	if err != nil {
		return nil, err
	}
	rt := &Runtime{
		scope:     spec.ID(),
		boundRepo: spec,
		Factory:   fac,
		Config:    h.Config,
		Store:     h.Store,
		Agents:    h.Agents,
		Forges:    h.Forges,
		Artifacts: h.Artifacts,
		Secrets:   h.Secrets,
	}
	if rt.Artifacts == nil {
		rt.Artifacts = h.Store
	}
	rt.Check()
	return rt, nil
}

func validSlug(s string) bool {
	if s == "" || len(s) > 64 || strings.HasPrefix(s, "-") || strings.HasPrefix(s, ".") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// SyncFactory fetches and validates a factory from a repository's trusted branch
// and persists the repository -> factory mapping and snapshot into SQL storage.
func (h *Host) SyncFactory(ctx context.Context, target FactoryTarget, w *storage.Write) (storage.FactoryRecord, error) {
	return h.syncFactory(ctx, target, false, false, w)
}

func (h *Host) syncFactory(ctx context.Context, target FactoryTarget, allowLocal, requireEnabled bool, w *storage.Write) (storage.FactoryRecord, error) {
	var rec storage.FactoryRecord
	if h.single != nil {
		return rec, errors.New("factory registration requires multi-factory service mode")
	}
	if target.Path != "" && !allowLocal {
		return rec, fmt.Errorf("%w: local factory path is not permitted over API", ErrInvalidFactory)
	}
	spec, err := forges.ParseRepo(target.Repository)
	if err != nil {
		return rec, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
	}
	if !forges.ValidBranch(target.Ref) {
		return rec, fmt.Errorf("%w: ref must be a bare branch name", ErrInvalidFactory)
	}
	subdir := strings.TrimSpace(target.Subdir)
	if subdir == "" {
		subdir = ".factory"
	}
	if subdir != "." && !filepath.IsLocal(subdir) {
		return rec, fmt.Errorf("%w: unsafe subdir", ErrInvalidFactory)
	}
	tokens, approver, err := checkServiceConfig(h.Config, h.Secrets, "")
	if err != nil {
		return rec, err
	}
	// Always authorize the repository against the forge allowlist before loading anything.
	fg, _, err := resolveAuthorizedForge(h.Config, h.Forges, h.Secrets, spec, false)
	if err != nil {
		return rec, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
	}

	var fac *f.Factory
	var rev, resolvedRef string
	if target.Path != "" {
		if h.Config.Service.Replaceable {
			return rec, fmt.Errorf("%w: local factory path is disallowed in replaceable service mode", ErrInvalidFactory)
		}
		fac, err = f.Load(target.Path)
		if err != nil {
			return rec, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
		}
		resolvedRef = target.Ref
	} else {
		// Fetch strictly from the configured trusted branch (never PR heads or tags).
		fetchSpec := spec
		if target.Ref != "" {
			fetchSpec.Ref = "refs/heads/" + target.Ref
		}
		snap, err := fg.Fetch(ctx, fetchSpec)
		if err != nil {
			return rec, fmt.Errorf("fetch factory repository: %w", err)
		}
		if !forges.ValidCommit(snap.Revision) || len(snap.Pack) == 0 {
			return rec, errors.New("forge returned invalid source snapshot")
		}
		base, err := os.MkdirTemp("", "ofr-sync-")
		if err != nil {
			return rec, err
		}
		defer os.RemoveAll(base)
		ws, err := checkout(ctx, base, "", "")
		if err != nil {
			return rec, err
		}
		if err = restorePack(ctx, ws, snap.Revision, snap.Pack); err != nil {
			return rec, err
		}
		facPath := ws.dir
		if subdir != "." {
			facPath = filepath.Join(ws.dir, subdir)
		}
		fac, err = f.Load(facPath)
		if err != nil {
			return rec, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
		}
		rev = snap.Revision
		resolvedRef = target.Ref
		if resolvedRef == "" {
			resolvedRef = snap.Ref
		}
	}

	slug := strings.TrimSpace(target.Factory)
	if slug == "" {
		slug = fac.Name
	}
	if !validSlug(slug) {
		return rec, fmt.Errorf("%w: invalid factory slug %q", ErrInvalidFactory, slug)
	}
	rt, err := h.buildRuntime(fac, spec.ID())
	if err != nil {
		return rec, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
	}
	if err = checkFactoryService(rt, tokens, approver); err != nil {
		return rec, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
	}
	snapshot, err := json.Marshal(fac)
	if err != nil {
		return rec, err
	}
	rec = storage.FactoryRecord{
		Repository: spec.ID(),
		Factory:    slug,
		Ref:        resolvedRef,
		Revision:   rev,
		Digest:     fac.Digest,
		Subdir:     subdir,
		Enabled:    true,
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	if requireEnabled {
		cur, _, err := h.Store.GetFactory(rec.Repository)
		if err != nil {
			return rec, err
		}
		if !cur.Enabled {
			return rec, storage.Conflict
		}
	}
	saved, err := h.Store.SaveFactory(rec, snapshot, w)
	if err != nil {
		return rec, err
	}
	h.mu.Lock()
	for name, existing := range h.byName {
		if existing.scope == saved.Repository && name != saved.Factory {
			delete(h.byName, name)
		}
	}
	h.byRepo[saved.Repository] = rt
	h.byName[saved.Factory] = rt
	h.mu.Unlock()
	return saved, nil
}

// ResyncFactory reloads an enabled persisted factory from its configured trusted branch.
func (h *Host) ResyncFactory(ctx context.Context, key string, w *storage.Write) (storage.FactoryRecord, error) {
	if h.single != nil {
		return storage.FactoryRecord{}, errors.New("factory sync requires multi-factory service mode")
	}
	rec, _, err := h.Store.GetFactory(key)
	if err != nil {
		return rec, err
	}
	if !rec.Enabled {
		return rec, storage.Conflict
	}
	return h.syncFactory(ctx, FactoryTarget{
		Repository: rec.Repository,
		Factory:    rec.Factory,
		Ref:        rec.Ref,
		Subdir:     rec.Subdir,
	}, false, true, w)
}

// DisableFactory soft-disables a factory in SQL and unloads it from active routing.
func (h *Host) DisableFactory(key string, w *storage.Write) (storage.FactoryRecord, error) {
	if h.single != nil {
		return storage.FactoryRecord{}, errors.New("factory disable requires multi-factory service mode")
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	rec, err := h.Store.DisableFactory(key, w)
	if err != nil {
		return rec, err
	}
	h.mu.Lock()
	delete(h.byRepo, rec.Repository)
	delete(h.byName, rec.Factory)
	h.mu.Unlock()
	return rec, nil
}

func (h *Host) ByRepo(repo string) *Runtime {
	if spec, err := forges.ParseRepo(repo); err == nil {
		repo = spec.ID()
	}
	if h.single != nil {
		if h.single.Plan.Repository == repo {
			return h.single
		}
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.byRepo[repo]
}

func (h *Host) ByName(name string) *Runtime {
	if h.single != nil {
		if h.single.Factory.Name == name {
			return h.single
		}
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.byName[name]
}

// Resolve selects the target Runtime for a run submission.
func (h *Host) Resolve(repo, factoryName string) (*Runtime, error) {
	if h.single != nil {
		if repo != "" {
			if spec, err := forges.ParseRepo(repo); err == nil {
				repo = spec.ID()
			}
			if repo != h.single.Plan.Repository {
				return nil, ErrFactoryNotFound
			}
		}
		if factoryName != "" && factoryName != h.single.Factory.Name {
			return nil, ErrFactoryNotFound
		}
		return h.single, nil
	}
	if repo == "" && factoryName == "" {
		return nil, fmt.Errorf("%w: specify repository or factory", ErrInvalidFactory)
	}
	var byR, byF *Runtime
	if repo != "" {
		spec, err := forges.ParseRepo(repo)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidFactory, err)
		}
		byR = h.ByRepo(spec.ID())
	}
	if factoryName != "" {
		byF = h.ByName(factoryName)
	}
	if repo != "" && factoryName != "" {
		if byR == nil || byF == nil {
			return nil, ErrFactoryNotFound
		}
		if byR != byF {
			return nil, fmt.Errorf("%w: repository and factory refer to different registrations", ErrInvalidFactory)
		}
		return byR, nil
	}
	if byR != nil {
		return byR, nil
	}
	if byF != nil {
		return byF, nil
	}
	return nil, ErrFactoryNotFound
}

// ForRun resolves the Runtime responsible for an existing persisted run.
func (h *Host) ForRun(r *storage.Run) *Runtime {
	if h.single != nil {
		return h.single
	}
	if r == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if rt := h.byRepo[r.Factory]; rt != nil {
		return rt
	}
	if r.Repository != "" {
		return h.byRepo[r.Repository]
	}
	return nil
}

// Active returns a snapshot of all enabled factories keyed by canonical repository ID.
func (h *Host) Active() map[string]*Runtime {
	if h.single != nil {
		return map[string]*Runtime{h.single.Factory.Name: h.single}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]*Runtime, len(h.byRepo))
	for k, v := range h.byRepo {
		out[k] = v
	}
	return out
}

func (h *Host) Record(key string) (storage.FactoryRecord, *Plan, error) {
	if h.single != nil {
		return storage.FactoryRecord{}, nil, sql.ErrNoRows
	}
	rec, _, err := h.Store.GetFactory(key)
	if err != nil {
		return rec, nil, err
	}
	h.mu.RLock()
	rt := h.byRepo[rec.Repository]
	h.mu.RUnlock()
	var plan *Plan
	if rt != nil {
		p := rt.Plan
		plan = &p
	}
	return rec, plan, nil
}

func (h *Host) ListRecords() ([]storage.FactoryRecord, error) {
	if h.single != nil {
		return nil, sql.ErrNoRows
	}
	return h.Store.ListFactories(false)
}

func (h *Host) Expire() error { return expireRuns(h.Store) }

func (h *Host) Abandon(ctx context.Context, id, reason string) error {
	if h.single != nil {
		return h.single.Abandon(ctx, id, reason)
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("record the reason with --reason")
	}
	if err := h.Admin(false, false); err != nil {
		return err
	}
	if err := h.Store.Acquire(ctx, h.Config.Storage.State); err != nil {
		return err
	}
	return abandonRun(h.Store, id, reason, false)
}

// ValidateStatic checks host-level config and any bootstrap factory targets offline.
func (h *Host) ValidateStatic() []string {
	var blocked []string
	if err := h.ServiceCheck(); err != nil {
		blocked = append(blocked, err.Error())
	}
	seen := map[string]bool{}
	for _, t := range h.Config.Factories {
		spec, err := forges.ParseRepo(t.Repository)
		if err != nil {
			blocked = append(blocked, fmt.Sprintf("factory %q: %v", t.Repository, err))
			continue
		}
		if seen[spec.ID()] {
			blocked = append(blocked, fmt.Sprintf("duplicate factory target %s", spec.ID()))
			continue
		}
		seen[spec.ID()] = true
		if !forges.ValidBranch(t.Ref) {
			blocked = append(blocked, fmt.Sprintf("%s: ref must be a bare branch name", spec.ID()))
		}
		if _, _, err = resolveAuthorizedForge(h.Config, h.Forges, h.Secrets, spec, false); err != nil {
			blocked = append(blocked, fmt.Sprintf("%s: %v", spec.ID(), err))
		}
		if t.Path != "" && h.Config.Service.Replaceable {
			blocked = append(blocked, fmt.Sprintf("%s: local path disallowed in replaceable service", spec.ID()))
		}
	}
	slices.Sort(blocked)
	return blocked
}
