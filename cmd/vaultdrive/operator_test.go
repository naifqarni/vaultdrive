package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestOperatorCommands(t *testing.T) {
	data := t.TempDir()
	testDB(t)
	t.Setenv("USER", "root")
	t.Setenv("SUDO_USER", "")
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := operatorCmd(append(args, "-data", data), &out)
		return out.String(), err
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "no operators yet") {
		t.Fatalf("list: %q %v", out, err)
	}
	out, err := run("add", "-name", "alice")
	if err != nil || !strings.Contains(out, "Setup code for alice") {
		t.Fatalf("add: %q %v", out, err)
	}
	if _, err := run("add", "-name", "alice"); err == nil {
		t.Fatal("added alice twice")
	}
	if _, err := run("add"); err == nil {
		t.Fatal("add without -name")
	}
	if _, err := run("frobnicate"); err == nil {
		t.Fatal("unknown command accepted")
	}
	if err := operatorCmd(nil, &bytes.Buffer{}); err == nil {
		t.Fatal("no command accepted")
	}
	if out, err := run("reset", "-name", "alice"); err != nil || !strings.Contains(out, "Setup code") {
		t.Fatalf("reset: %q %v", out, err)
	}
	if out, err := run("disable", "-name", "alice"); err != nil || !strings.Contains(out, "disabled") {
		t.Fatalf("disable: %q %v", out, err)
	}
	// Alice never set her account up, so it cannot simply be enabled.
	if _, err := run("enable", "-name", "alice"); err == nil || !strings.Contains(err.Error(), "reset") {
		t.Fatalf("enable: %v", err)
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "alice") || !strings.Contains(out, "disabled") {
		t.Fatalf("list: %q %v", out, err)
	}
	if out, err := run("verify-log"); err != nil || !strings.Contains(out, "intact: 3 entries") {
		t.Fatalf("verify-log: %q %v", out, err)
	}
}
