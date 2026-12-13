package runtime

import (
	"context"
	"errors"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"os/user"
	"strings"
)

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
	r, e := rt.Store.Get(id)
	if e != nil {
		return e
	}
	if r.Status != "outcome_unknown" && !(rt.Config.Service.Deployment == "" && (r.Status == "running" || r.Status == "cancel_requested")) {
		return errors.New("only unresolved attempts can be abandoned")
	}
	u, e := user.Current()
	if e != nil {
		return e
	}
	r.Write = &storage.Write{Actor: u.Username, Decision: reason}
	return rt.Store.Save(r, "abandoned", "unknown")
}
