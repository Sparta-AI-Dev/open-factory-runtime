package runtime

import (
	"context"
	"errors"
	"fmt"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"slices"
	"strings"
	"time"
)

func hasGates(fac *f.Factory) bool {
	for _, g := range fac.Gates {
		if len(g) > 0 {
			return true
		}
	}
	return false
}
func (rt *Runtime) ServiceCheck() error {
	c := rt.Config
	s := c.Service
	if strings.TrimSpace(s.Deployment) == "" || c.Trusted || c.Storage.State.Type == "memory" || c.Storage.Artifacts.Type == "memory" {
		return errors.New("service requires deployment identity, persistent storage and isolated workers")
	}
	if s.Replaceable && (c.Storage.State.Type != "postgres" || c.Storage.Artifacts.Type != "s3" || rt.Plan.Checkout != "" && s.Revision == "") {
		return errors.New("replaceable service requires PostgreSQL, S3 and an explicit revision when using a repository")
	}
	if c.Storage.Artifacts.Type == "azure-blob" || c.Storage.Artifacts.Type == "gcs" {
		return errors.New("service supports filesystem or S3 artifacts")
	}
	if s.GateHours < 0 || s.GateHours > 8760 {
		return errors.New("invalid gateHours")
	}
	tokens := map[string]bool{}
	approver := false
	for name, client := range s.Clients {
		v, ok := rt.Secrets.Lookup(client.Token)
		if name == "" || !ok || len(v) < 24 || tokens[v] || strings.ContainsAny(v, " \t\n\r") {
			return errors.New("each named API principal requires its own token of at least 24 characters")
		}
		tokens[v] = true
		for _, role := range client.Permissions {
			if !slices.Contains([]string{"read", "submit", "cancel", "approve", "publish"}, role) {
				return fmt.Errorf("unknown permission %q", role)
			}
		}
		if slices.Contains(client.Permissions, "approve") && slices.Contains(client.Permissions, "read") {
			approver = true
		}
	}
	if hasGates(rt.Factory) && !approver {
		return errors.New("service gates require a client with read and approve permissions")
	}
	for _, hook := range rt.Factory.Webhooks {
		if v, _ := rt.Secrets.Lookup(f.Str(hook.Data["secretName"])); tokens[v] {
			return errors.New("webhook and management credentials must differ")
		}
	}
	return rt.Ready()
}
func (rt *Runtime) Admin(create, readonly bool) error {
	c := rt.Config
	if create && c.Service.Deployment != "" {
		if e := rt.ServiceCheck(); e != nil {
			return e
		}
	}
	s, e := storage.OpenMode(c.Storage.State, c.Storage.Artifacts, rt.Factory.Name, c.Service.Deployment, create, readonly)
	if e != nil {
		return e
	}
	rt.Store = s
	rt.Artifacts = s
	return nil
}

// PrepareService opens existing state. Only explicit provisioning may create it.
func (rt *Runtime) PrepareService(ctx context.Context) error {
	if e := rt.ServiceCheck(); e != nil {
		return e
	}
	if e := rt.Admin(false, false); e != nil {
		return e
	}
	if e := rt.Store.Acquire(ctx, rt.Config.Storage.State); e != nil {
		return e
	}
	if e := rt.prepareSource(ctx, false); e != nil {
		return e
	}
	for _, status := range []string{"running", "cancel_requested"} {
		for {
			ids, e := rt.Store.IDs(status, 32, 0)
			if e != nil {
				return e
			}
			if len(ids) == 0 {
				break
			}
			for _, id := range ids {
				r, e := rt.Store.Get(id)
				if e != nil {
					return e
				}
				next := "queued"
				effect := ""
				if r.Attempt != "" {
					next = "outcome_unknown"
					effect = "unknown"
				} else if status == "cancel_requested" {
					next = "cancelled"
				}
				if r.Digest != rt.Plan.Digest && next == "queued" {
					next = "blocked"
				}
				if e = rt.Store.Save(r, next, effect); e != nil {
					return e
				}
			}
		}
	}
	return rt.Expire()
}
func (rt *Runtime) Expire() error {
	ids, e := rt.Store.IDs("waiting", 64, time.Now().Unix())
	if e != nil {
		return e
	}
	for _, id := range ids {
		r, e := rt.Store.Get(id)
		if e != nil {
			return e
		}
		if r.Status == "waiting" && r.Expires > 0 && r.Expires <= time.Now().Unix() {
			if e = rt.Store.Save(r, "expired", ""); e != nil && !errors.Is(e, storage.Conflict) {
				return e
			}
		}
	}
	return nil
}
func (rt *Runtime) Provision(ctx context.Context) error {
	if e := rt.Admin(true, false); e != nil {
		return e
	}
	if rt.Config.Service.Deployment == "" {
		return nil
	}
	if e := rt.Store.Acquire(ctx, rt.Config.Storage.State); e != nil {
		return e
	}
	return rt.prepareSource(ctx, true)
}
