package main

import (
	"os"
	"strings"
	"testing"
)

func cli(t *testing.T, args ...string) error {
	t.Helper()
	cmd := command()
	cmd.SetArgs(args)
	return cmd.ExecuteContext(t.Context())
}

func TestProject(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for _, args := range [][]string{{"init"}, {"validate"}, {"run", "check the project"}, {"runs"}} {
		if err := cli(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, path := range []string{".factory/factory.yaml", ".runtime/runtime.db", ".runtime/.gitignore", ".runtime/artifacts"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{".factory/.runtime", ".factory/.gitignore"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected generated file in factory: %s", path)
		}
	}
	if err := cli(t, "init"); err == nil {
		t.Fatal("overwrote existing factory")
	}
	if err := cli(t, "validate", "-f", "."); err == nil {
		t.Fatal("ignored explicit directory")
	}
	if err := cli(t, "plan", "--image", "example", "--trusted"); err == nil {
		t.Fatal("accepted conflicting execution modes")
	}
	if err := cli(t, "plan", "--image", "-invalid"); err == nil || !strings.Contains(err.Error(), "invalid runner image") {
		t.Fatalf("invalid image: %v", err)
	}
}

func TestStandaloneAndWebhook(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OFR_WEBHOOK_TOKEN", "")
	if err := os.WriteFile(".gitignore", []byte("existing"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cli(t, "init", "-f", ".", "--template", "webhook"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(".gitignore"); err != nil || string(b) != "existing" {
		t.Fatal("project ignore rules changed")
	}
	if err := cli(t, "validate"); err != nil {
		t.Fatal(err)
	}
	if err := cli(t, "start", "--listen", "invalid"); err == nil || !strings.Contains(err.Error(), "--config") {
		t.Fatalf("missing service config: %v", err)
	}
}

func TestCommandSurface(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	var names []string
	for _, c := range command().Commands() {
		if !c.Hidden {
			names = append(names, c.Name())
		}
	}
	if strings.Join(names, " ") != "cancel dispatch init plan resume run runs start storage validate" {
		t.Fatal(names)
	}
	var actions []string
	for _, action := range new(cliOptions).storageCommand().Commands() {
		actions = append(actions, action.Name())
	}
	if strings.Join(actions, " ") != "abandon init status" {
		t.Fatal(actions)
	}
	for _, args := range [][]string{
		{"start", "--trusted"}, {"resume", "ID", "--ephemeral"}, {"runs", "--logs"}, {"runs", "--publish"},
		{"runs", "ID", "--logs", "--publish"},
		{"runs", "ID", "--logs", "--artifacts"},
		{"storage", "status", "--reason", "x"}, {"storage", "abandon", "ID"},
	} {
		if err := cli(t, args...); err == nil || strings.Contains(err.Error(), "factory.yaml") {
			t.Fatalf("%v should fail before opening a factory: %v", args, err)
		}
	}
	if err := cli(t, "plan", "--capabilities"); err != nil {
		t.Fatal(err)
	}
	if err := cli(t, "init"); err != nil {
		t.Fatal(err)
	}
	if err := cli(t, "storage", "status"); err == nil {
		t.Fatal("missing store")
	}
	if _, err := os.Stat(".runtime/runtime.db"); !os.IsNotExist(err) {
		t.Fatal("status created a database")
	}
	if err := cli(t, "storage", "init"); err != nil {
		t.Fatal(err)
	}
	if err := cli(t, "storage", "status"); err != nil {
		t.Fatal(err)
	}
}
