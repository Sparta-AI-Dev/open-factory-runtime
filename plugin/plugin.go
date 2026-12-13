// Package plugin is the public in-process extension contract.
package plugin

import "context"

type Request struct {
	Prompt, Model, Workspace string
	Secrets                  map[string]string `json:"-"`
}
type Agent interface {
	Run(context.Context, Request) (string, error)
}
type Event struct {
	Provider, Event, Delivery string
	Payload                   map[string]any
}
type EventSource interface {
	Start(context.Context, func(Event) error) error
}
type Secrets interface{ Lookup(string) (string, bool) }
type Command struct {
	Program    string
	Args       []string
	Input, Dir string
	Env        map[string]string
}
type Runner interface {
	Execute(context.Context, Command) (string, error)
}
type ArtifactStore interface {
	Put(context.Context, string, string, []byte) (string, error)
}
