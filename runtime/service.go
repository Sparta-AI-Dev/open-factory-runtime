package runtime

import (
	"context"
	"errors"
	"fmt"
	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	"github.com/Sparta-AI-Dev/open-factory-runtime/storage"
	"github.com/robfig/cron/v3"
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

// checkWorkerSecrets refuses to expose controller-only credentials to worker sandboxes.
func checkWorkerSecrets(c Config) error {
	if len(c.Secrets) == 0 {
		return nil
	}
	reserved := map[string]bool{}
	if env := c.Storage.State.ConnectionString.Env; env != "" {
		reserved[env] = true
	}
	for _, client := range c.Service.Clients {
		if client.Token != "" {
			reserved[client.Token] = true
		}
	}
	for _, fc := range c.Forges {
		if fc.Token != "" {
			reserved[fc.Token] = true
		}
		if fc.WebhookSecret != "" {
			reserved[fc.WebhookSecret] = true
		}
	}
	for _, allowed := range c.Secrets {
		if reserved[allowed] {
			return fmt.Errorf("controller credential %s cannot be exposed in worker secrets allowlist", allowed)
		}
	}
	return nil
}

func checkServiceConfig(c Config, secrets plugin.Secrets, checkout string) (map[string]bool, bool, error) {
	s := c.Service
	if strings.TrimSpace(s.Deployment) == "" || c.Trusted || c.Storage.State.Type == "memory" || c.Storage.Artifacts.Type == "memory" {
		return nil, false, errors.New("service requires deployment identity, persistent storage and isolated workers")
	}
	if s.Replaceable && (c.Storage.State.Type != "postgres" || c.Storage.Artifacts.Type != "s3" || checkout != "" && s.Revision == "") {
		return nil, false, errors.New("replaceable service requires PostgreSQL, S3 and an explicit revision when using a repository")
	}
	if c.Storage.Artifacts.Type == "azure-blob" || c.Storage.Artifacts.Type == "gcs" {
		return nil, false, errors.New("service supports filesystem or S3 artifacts")
	}
	if s.GateHours < 0 || s.GateHours > 8760 {
		return nil, false, errors.New("invalid gateHours")
	}
	if err := checkWorkerSecrets(c); err != nil {
		return nil, false, err
	}
	tokens := map[string]bool{}
	approver := false
	for name, client := range s.Clients {
		v, ok := secrets.Lookup(client.Token)
		if name == "" || !ok || len(v) < 24 || tokens[v] || strings.ContainsAny(v, " \t\n\r") {
			return nil, false, errors.New("each named API principal requires its own token of at least 24 characters")
		}
		tokens[v] = true
		for _, role := range client.Permissions {
			if !slices.Contains([]string{"read", "submit", "cancel", "approve", "publish", "admin"}, role) {
				return nil, false, fmt.Errorf("unknown permission %q", role)
			}
		}
		if slices.Contains(client.Permissions, "approve") && slices.Contains(client.Permissions, "read") {
			approver = true
		}
	}
	for name, fc := range c.Forges {
		if fc.Token != "" {
			if v, ok := secrets.Lookup(fc.Token); ok && v != "" && tokens[v] {
				return nil, false, errors.New("forge and management credentials must differ")
			}
		}
		if fc.WebhookSecret == "" {
			continue
		}
		v, ok := secrets.Lookup(fc.WebhookSecret)
		if !ok || v == "" {
			return nil, false, fmt.Errorf("set %s for forge %s webhookSecret", fc.WebhookSecret, name)
		}
		if tokens[v] {
			return nil, false, errors.New("webhook and management credentials must differ")
		}
	}
	return tokens, approver, nil
}

func checkFactoryService(rt *Runtime, tokens map[string]bool, approver bool) error {
	if hasGates(rt.Factory) && !approver {
		return errors.New("service gates require a client with read and approve permissions")
	}
	for name, hook := range rt.Factory.Webhooks {
		if hook.Data["enabled"] == false {
			continue
		}
		key := f.Str(hook.Data["secretName"])
		v, _ := rt.Secrets.Lookup(key)
		if v != "" && tokens[v] {
			return errors.New("webhook and management credentials must differ")
		}
		if rt.scope != "" && v == "" {
			return fmt.Errorf("set %s before registering webhook %s", key, name)
		}
	}
	for name, doc := range rt.Factory.Automations {
		if doc.Data["enabled"] == false {
			continue
		}
		for _, v := range f.List(doc.Data["triggers"]) {
			sc := f.Obj(f.Obj(v)["schedule"])
			if sc == nil {
				continue
			}
			if _, err := cron.ParseStandard(f.Str(sc["cron"])); err != nil {
				return fmt.Errorf("automation %s invalid cron: %w", name, err)
			}
		}
	}
	return rt.Ready()
}

func (rt *Runtime) ServiceCheck() error {
	tokens, approver, err := checkServiceConfig(rt.Config, rt.Secrets, rt.Plan.Checkout)
	if err != nil {
		return err
	}
	return checkFactoryService(rt, tokens, approver)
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

func recoverRuns(store *storage.Store, digestFor func(*storage.Run) string) error {
	for _, status := range []string{"running", "cancel_requested"} {
		for {
			ids, e := store.IDs(status, 32, 0)
			if e != nil {
				return e
			}
			if len(ids) == 0 {
				break
			}
			for _, id := range ids {
				r, e := store.Get(id)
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
				if next == "queued" {
					want := digestFor(r)
					if want == "" || r.Digest != want {
						next = "blocked"
					}
				}
				if e = store.Save(r, next, effect); e != nil {
					return e
				}
			}
		}
	}
	return expireRuns(store)
}

func expireRuns(store *storage.Store) error {
	ids, e := store.IDs("waiting", 64, time.Now().Unix())
	if e != nil {
		return e
	}
	for _, id := range ids {
		r, e := store.Get(id)
		if e != nil {
			return e
		}
		if r.Status == "waiting" && r.Expires > 0 && r.Expires <= time.Now().Unix() {
			if e = store.Save(r, "expired", ""); e != nil && !errors.Is(e, storage.Conflict) {
				return e
			}
		}
	}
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
	return recoverRuns(rt.Store, func(*storage.Run) string { return rt.Plan.Digest })
}

func (rt *Runtime) Expire() error { return expireRuns(rt.Store) }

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
