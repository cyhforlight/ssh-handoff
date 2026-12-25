//go:build windows

package main

import (
	"strings"
	"testing"
)

func TestRegistryReservesPlinkTargetBeforeStartup(t *testing.T) {
	registry := &sessionRegistry{dir: t.TempDir()}
	spec := testSessionSpec("example.com", modeExec)
	first, err := registry.create(spec)
	if err != nil {
		t.Fatal(err)
	}
	// No Plink process or sharing pipe exists yet.
	spec.Mode = modeShellPTY
	spec.Connection.Identity = "other.ppk"
	if _, err := registry.create(spec); err == nil || !strings.Contains(err.Error(), first.ID) {
		t.Fatalf("expected conflict with %s, got %v", first.ID, err)
	}
	spec.Connection.Port++
	if _, err := registry.create(spec); err != nil {
		t.Fatalf("different port: %v", err)
	}
}
