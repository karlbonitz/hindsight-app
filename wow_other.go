//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
)

func platformCandidates() []string {
	out := []string{"/Applications/World of Warcraft"}
	if runtime.GOOS == "darwin" {
		out = append(out, pathsInProductDBWith("/Users/Shared/Battle.net/Agent/product.db", macInstallPathRe)...)
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out,
			filepath.Join(home, "Applications", "World of Warcraft"),
			filepath.Join(home, "Games", "world-of-warcraft", "drive_c", "Program Files (x86)", "World of Warcraft"),
		)
	}
	// WSL: Windows drives mounted under /mnt.
	for _, drive := range "cdefgh" {
		base := "/mnt/" + string(drive)
		for _, rel := range []string{
			"Program Files (x86)/World of Warcraft", "Program Files/World of Warcraft", "World of Warcraft",
			"Games/World of Warcraft", "Blizzard/World of Warcraft", "Battle.net/World of Warcraft",
		} {
			out = append(out, filepath.Join(base, rel))
		}
	}
	return out
}
