package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const MaxBlob = 64 << 20

func (s *Store) ref(id, name string) (string, string, error) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." || !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return "", "", errors.New("unsafe artifact path")
	}
	c := s.Artifacts
	key := strings.TrimPrefix(strings.Trim(c.Prefix, "/")+"/"+id+"/"+name, "/")
	switch c.Type {
	case "", "filesystem":
		if c.Path == "" {
			c.Path = ".runtime/artifacts"
		}
		return filepath.Join(c.Path, id, name), key, nil
	case "s3":
		return "s3://" + c.Bucket + "/" + key, key, nil
	case "gcs":
		return "gs://" + c.Bucket + "/" + key, key, nil
	case "azure-blob":
		return "https://" + c.Account + ".blob.core.windows.net/" + c.Container + "/" + key, key, nil
	default:
		return "", "", errors.New("unsupported artifact storage")
	}
}
func (s *Store) transfer(ctx context.Context, ref, key, path string, upload bool) error {
	c := s.Artifacts
	a, b, action := ref, path, "download"
	if upload {
		a, b, action = path, ref, "upload"
	}
	var cmd *exec.Cmd
	switch c.Type {
	case "s3":
		cmd = exec.CommandContext(ctx, "aws", "s3", "cp", a, b, "--only-show-errors")
		if c.Region != "" {
			cmd.Args = append(cmd.Args, "--region", c.Region)
		}
	case "gcs":
		cmd = exec.CommandContext(ctx, "gcloud", "storage", "cp", a, b)
	case "azure-blob":
		cmd = exec.CommandContext(ctx, "az", "storage", "blob", action, "--auth-mode", "login", "--account-name", c.Account, "--container-name", c.Container, "--name", key, "--file", path, "--overwrite", "true")
	default:
		return errors.New("unsupported cloud transfer")
	}
	if e := cmd.Run(); e != nil {
		return fmt.Errorf("%s %s: %w", c.Type, action, e)
	}
	return nil
}
func (s *Store) Put(ctx context.Context, id, name string, data []byte) (string, error) {
	if len(data) > MaxBlob {
		return "", errors.New("artifact exceeds 64 MiB")
	}
	if s.Artifacts.Type == "memory" {
		return "", nil
	}
	ref, key, e := s.ref(id, Hash(data)+"-"+name)
	if e != nil {
		return "", e
	}
	dir := ""
	local := s.Artifacts.Type == "" || s.Artifacts.Type == "filesystem"
	if local {
		dir = filepath.Dir(ref)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return "", e
		}
	}
	f, e := os.CreateTemp(dir, ".publish-")
	if e != nil {
		return "", e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(data)
	if e == nil && local {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return "", e
	}
	if ce != nil {
		return "", ce
	}
	if !local {
		if e = s.transfer(ctx, ref, key, f.Name(), true); e != nil {
			return "", e
		}
		return ref, nil
	}
	if e = os.Link(f.Name(), ref); e != nil && !os.IsExist(e) {
		return "", e
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{dir, filepath.Dir(dir)} {
			h, e := os.Open(p)
			if e != nil {
				return "", e
			}
			e = h.Sync()
			h.Close()
			if e != nil {
				return "", e
			}
		}
	}
	_, e = s.Read(ctx, id, ref)
	return ref, e
}

// Read accepts only a content-addressed reference under the configured run.
func (s *Store) Read(ctx context.Context, id, ref string) ([]byte, error) {
	name := filepath.Base(ref)
	expected, key, e := s.ref(id, name)
	if e != nil || ref != expected || len(name) < 66 || name[64] != '-' {
		return nil, errors.New("invalid artifact reference")
	}
	path := ref
	if s.Artifacts.Type != "" && s.Artifacts.Type != "filesystem" {
		d, e := os.MkdirTemp("", "ofr-read-")
		if e != nil {
			return nil, e
		}
		defer os.RemoveAll(d)
		path = filepath.Join(d, "object")
		if e = s.transfer(ctx, ref, key, path, false); e != nil {
			return nil, e
		}
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, MaxBlob+1))
	if e != nil {
		return nil, e
	}
	if len(b) > MaxBlob || Hash(b) != name[:64] {
		return nil, errors.New("artifact digest mismatch")
	}
	return b, nil
}
