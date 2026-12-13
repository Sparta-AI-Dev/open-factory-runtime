// Package spec validates offline against the unmodified vendored OFS schemas.
package spec

import (
	"bytes"
	"embed"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"sync"
)

//go:embed upstream/schemas/*.json
var files embed.FS
var schemas = sync.OnceValue(func() map[string]*jsonschema.Schema {
	c := jsonschema.NewCompiler()
	entries, _ := files.ReadDir("upstream/schemas")
	for _, e := range entries {
		b, _ := files.ReadFile("upstream/schemas/" + e.Name())
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			panic(err)
		}
		if err = c.AddResource("https://ofs.invalid/"+e.Name(), v); err != nil {
			panic(err)
		}
	}
	m := map[string]*jsonschema.Schema{}
	for _, e := range entries {
		m[e.Name()] = c.MustCompile("https://ofs.invalid/" + e.Name())
	}
	return m
})

func Validate(kind string, v any) error { return schemas()[kind+".schema.json"].Validate(v) }
