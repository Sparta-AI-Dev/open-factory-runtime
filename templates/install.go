// Package templates installs OFS definitions without running template code.
package templates

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Sparta-AI-Dev/open-factory-runtime/factory"
)

//go:embed default webhook
var builtin embed.FS

// Install stages and validates the selected template before touching the project.
// An HTTPS source must have its factory.yaml at the repository root.
func Install(ctx context.Context, dest, source, ref string) error {
	scratch, err := os.MkdirTemp("", "ofr-init-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	stage := filepath.Join(scratch, "factory")

	remote := strings.HasPrefix(source, "https://")
	if ref != "" && !remote {
		return fmt.Errorf("--ref requires an HTTPS Git template")
	}
	var tree fs.FS
	if source == "default" || source == "webhook" {
		tree, err = fs.Sub(builtin, "default")
		if err != nil {
			return err
		}
	} else {
		if remote {
			clone := filepath.Join(scratch, "repo")
			if err := cloneTemplate(ctx, source, ref, clone); err != nil {
				return err
			}
			source = clone
		}
		root, err := os.OpenRoot(source)
		if err != nil {
			return fmt.Errorf("open template directory: %w", err)
		}
		defer root.Close()
		tree = root.FS()
	}
	if err := stageTemplate(tree, stage); err != nil {
		return err
	}
	if source == "webhook" {
		extra, err := fs.Sub(builtin, "webhook")
		if err != nil {
			return err
		}
		if err := os.CopyFS(stage, extra); err != nil {
			return err
		}
	}

	template, err := factory.Load(stage)
	if err != nil {
		return fmt.Errorf("invalid factory template: %w", err)
	}
	return install(stage, dest, template.Digest)
}

func cloneTemplate(ctx context.Context, source, ref, dest string) error {
	u, err := url.Parse(source)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("use an HTTPS Git URL without credentials, query or fragment")
	}
	args := []string{"-c", "core.hooksPath=" + os.DevNull, "clone", "--quiet", "--depth=1", "--single-branch"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "--", source, dest)...)
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=https", "GIT_TERMINAL_PROMPT=0")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clone template: %w (check the repository URL, access and branch or tag)", err)
	}
	return nil
}

// Only install the standard OFS tree. In particular, leave behind .git,
// .ofr, local configuration, CI jobs and application files.
func stageTemplate(src fs.FS, stage string) error {
	if info, err := fs.Stat(src, "factory.yaml"); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("template must contain factory.yaml at its root")
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	return fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		include := !strings.HasPrefix(d.Name(), ".")
		if path == d.Name() {
			switch path {
			case "factory.yaml":
				include = !d.IsDir()
			case "workers", "skills", "stages", "automations", "runners", "webhooks", "scorers", "benchmarks":
				include = d.IsDir() || d.Type()&os.ModeSymlink != 0
			default:
				include = false
			}
		}
		if !include {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := filepath.Join(stage, filepath.FromSlash(path))
		if d.IsDir() {
			return os.Mkdir(name, 0755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported template file %s (links and special files are not allowed)", path)
		}
		data, err := fs.ReadFile(src, path)
		if err != nil {
			return err
		}
		return os.WriteFile(name, data, 0644)
	})
}

// Preserve existing project files and undo only entries we created on error.
func install(stage, dest, digest string) (err error) {
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	// Keep run history private without changing an existing project's ignore rules.
	if _, err := root.Lstat(".gitignore"); os.IsNotExist(err) {
		if err := os.WriteFile(filepath.Join(stage, ".gitignore"), []byte("/.ofr/\n"), 0644); err != nil {
			return err
		}
	}
	var created []string
	defer func() {
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				_ = root.Remove(created[i])
			}
		}
	}()
	src := os.DirFS(stage)
	err = fs.WalkDir(src, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		name := filepath.FromSlash(path)
		if info, err := root.Lstat(name); err == nil {
			if d.IsDir() && info.IsDir() {
				return nil
			}
			return fmt.Errorf("refusing to overwrite %s", filepath.Join(dest, name))
		} else if !os.IsNotExist(err) {
			return err
		}
		if d.IsDir() {
			if err := root.Mkdir(name, 0755); err != nil {
				return err
			}
			created = append(created, name)
			return nil
		}
		data, err := fs.ReadFile(src, path)
		if err != nil {
			return err
		}
		out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		created = append(created, name)
		if _, err := out.Write(data); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		return err
	}
	installed, err := factory.Load(dest)
	if err != nil {
		return fmt.Errorf("check installed factory: %w", err)
	}
	if installed.Digest != digest {
		return fmt.Errorf("existing files change this factory, choose a separate folder with -f")
	}
	return nil
}
