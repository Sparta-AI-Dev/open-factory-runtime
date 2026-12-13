package runtime

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	f "github.com/Sparta-AI-Dev/open-factory-runtime/factory"
)

var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (rt *Runtime) workerSecret(name string) (string, error) {
	if !secretName.MatchString(name) {
		return "", errors.New("expected a secret name such as PACKAGE_TOKEN")
	}
	key := "OFR_SECRET_" + name
	if rt.controllerCredential(key) || rt.controllerCredential(name) {
		return "", fmt.Errorf("controller credential %s cannot be a worker secret", name)
	}
	value, ok := rt.Secrets.Lookup(key)
	if !ok || value == "" {
		return "", fmt.Errorf("set %s for worker secret %s", key, name)
	}
	return value, nil
}

func (rt *Runtime) controllerCredential(key string) bool {
	if strings.EqualFold(key, rt.Config.Storage.State.ConnectionString.Env) {
		return true
	}
	for _, client := range rt.Config.Service.Clients {
		if strings.EqualFold(key, client.Token) {
			return true
		}
	}
	for _, forge := range rt.Config.Forges {
		if strings.EqualFold(key, forge.Token) {
			return true
		}
	}
	for _, hook := range rt.Factory.Webhooks {
		if strings.EqualFold(key, f.Str(hook.Data["secretName"])) {
			return true
		}
	}
	return false
}
