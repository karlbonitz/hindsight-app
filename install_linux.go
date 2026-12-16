//go:build !windows && !darwin

package main

// Linux, for now: Hindsight runs from wherever it is, with no install step. Installing (a menu
// entry, starting at sign-in) comes in a later version. Uninstalling still removes its files from
// the WoW folders, its settings and the program.

import (
	"errors"
	"os"
	"path/filepath"
)

func platformSupports() supports { return supports{} }

func currentInstall() InstallInfo { return InstallInfo{Running: runningExe()} }

func installSelf(string, bool) (string, error) {
	return "", errors.New("installing isn't available on this system yet")
}

func refreshRegistration(string) {}

func (a *App) prepareInstall() {}

func autostartEnabled() bool { return false }

func setAutostart(bool) error {
	return errors.New("starting at sign-in isn't available on this system yet")
}

func platformRegistrations() []removal { return nil }

func platformProgram() []removal {
	return []removal{{Path: runningExe(), What: "The Hindsight program", later: true}}
}

// removeLater: a running program can delete itself here.
func removeLater(paths []string) {
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			_ = os.Remove(p)
		}
	}
}

func platformReads() []pathNote { return nil }

func platformWrites() []pathNote {
	return []pathNote{{filepath.Dir(runningExe()), "The program (wherever you put it)."}}
}

func browseRoots() []string {
	roots := []string{"/"}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append([]string{home}, roots...)
	}
	return roots
}
