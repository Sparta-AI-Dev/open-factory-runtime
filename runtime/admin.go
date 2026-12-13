package runtime

import (
	"context"
	"errors"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os/user"
	"strings"
)

func (rt *Runtime) Migrate(ctx context.Context, old Config, apply bool) (map[string]int, error) {
	if old.Storage.State.Type != "postgres" && old.Storage.State.Path == "" {
		return nil, errors.New("set source storage.state.path explicitly")
	}
	if apply {
		if rt.Config.Storage.State.Type == "memory" || rt.Config.Storage.Artifacts.Type == "memory" {
			return nil, errors.New("persistent destination required")
		}
		if e := rt.Provision(ctx); e != nil {
			return nil, e
		}
	}
	return storage.ImportV1(ctx, old.Storage.State, old.Storage.Artifacts, rt.Factory.Name, rt.Store)
}

func abandonRun(store *storage.Store, id, reason string, standalone bool) error {
	r, err := store.Get(id)
	if err != nil {
		return err
	}
	if r.Status != "outcome_unknown" && !(standalone && (r.Status == "running" || r.Status == "cancel_requested")) {
		return errors.New("only unresolved attempts can be abandoned")
	}
	u, err := user.Current()
	if err != nil {
		return err
	}
	r.Write = &storage.Write{Actor: u.Username, Decision: reason}
	return store.Save(r, "abandoned", "unknown")
}

func (rt *Runtime) Abandon(ctx context.Context, id, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("record the reason with --reason")
	}
	if e := rt.Admin(false, false); e != nil {
		return e
	}
	if rt.Config.Service.Deployment != "" {
		if e := rt.Store.Acquire(ctx, rt.Config.Storage.State); e != nil {
			return e
		}
	}
	return abandonRun(rt.Store, id, reason, rt.Config.Service.Deployment == "")
}
