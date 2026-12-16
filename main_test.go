package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain switches off finding WoW on this computer: tests only ever see the fake WoW folders
// they make in temporary folders, never a real install (whose saved data a test could delete).
func TestMain(m *testing.M) {
	discoverCandidates = func() []string { return nil }
	// Nor the registry, the Start menu or the startup entry, and nothing is removed after exit.
	registrations = func() []removal { return nil }
	removeAfterExit = func([]string) {}
	setStartAtLogin = func(bool) error { return nil }
	os.Exit(m.Run())
}

// mustBeTemp stops a test before it touches a folder outside the temporary folder.
func mustBeTemp(t *testing.T, paths ...string) {
	t.Helper()
	tmp, _ := filepath.Abs(os.TempDir())
	for _, p := range paths {
		abs, _ := filepath.Abs(p)
		if !strings.HasPrefix(strings.ToLower(abs), strings.ToLower(tmp)+string(filepath.Separator)) {
			t.Fatalf("refusing to run: %s is outside the temporary folder %s", p, tmp)
		}
	}
}
