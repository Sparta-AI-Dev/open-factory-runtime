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
type RepoSpec struct {
	Forge, Owner, Name, Ref string
}

func (r RepoSpec) ID() string { return r.Forge + "/" + r.Owner + "/" + r.Name }

type SourceSnapshot struct {
	Repository, Revision, Ref string
	Pack                      []byte
}
type PublishRequest struct {
	Repo                              RepoSpec
	BaseRef, BaseRevision, HeadBranch string
	Title, Body, RunID                string
	Draft                             bool
	Patch, SourcePack                 []byte
}
type Publication struct {
	URL      string `json:"url"`
	Number   int    `json:"number,omitempty"`
	Branch   string `json:"branch"`
	Base     string `json:"base"`
	Revision string `json:"revision"`
	Draft    bool   `json:"draft"`
}
type Forge interface {
	Fetch(context.Context, RepoSpec) (SourceSnapshot, error)
	Publish(context.Context, PublishRequest) (Publication, error)
}
