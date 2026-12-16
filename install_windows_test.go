//go:build windows

package main

// Runs on Windows only. These touch nothing but temporary folders: no registry, no Start menu.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCreateShortcut(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "Start Menu", "Programs", "Hindsight test.lnk")
	target := filepath.Join(os.Getenv("SystemRoot"), "System32", "notepad.exe")
	if err := createShortcut(link, target, "", dir, "Hindsight test shortcut"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(link)
	if err != nil {
		t.Fatal(err)
	}
	// A Shell Link file starts with its header size, 0x4C.
	if len(data) < 0x4C || data[0] != 0x4C || data[1] != 0 {
		t.Fatalf("not a .lnk file: % x", data[:min(len(data), 8)])
	}
}

func TestRemoveLaterAfterExit(t *testing.T) {
	base := t.TempDir()
	prog := filepath.Join(base, "Program Files & (x86)", "Hindsight", "Hindsight.exe") // characters cmd treats specially
	window := filepath.Join(base, "Local", "Hindsight")
	shared := filepath.Join(base, "Shared", "Hindsight", "Hindsight.exe") // its folder holds someone else's file too
	other := filepath.Join(filepath.Dir(shared), "keep me.txt")
	for _, f := range []string{prog, prog + ".old", filepath.Join(window, "Window", "Default", "data"), shared, other} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removeLater([]string{window, prog, shared})
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && (exists(prog) || exists(window) || exists(shared)) {
		time.Sleep(300 * time.Millisecond)
	}
	if exists(prog) || exists(prog+".old") || exists(filepath.Dir(prog)) {
		t.Errorf("program left: exe %v old %v folder %v", exists(prog), exists(prog+".old"), exists(filepath.Dir(prog)))
	}
	if exists(window) {
		t.Errorf("window data left")
	}
	if exists(shared) {
		t.Errorf("shared folder's program left")
	}
	if !exists(other) {
		t.Errorf("removed someone else's file")
	}
}

func TestFindsEdgeAndListsWindows(t *testing.T) {
	t.Logf("Edge: %q", findEdge())
	t.Logf("open Hindsight windows: %d", len(appWindows()))
}
