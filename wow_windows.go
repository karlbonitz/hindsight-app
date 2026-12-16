//go:build windows

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

func platformCandidates() []string {
	var out []string
	for _, key := range []string{
		`SOFTWARE\WOW6432Node\Blizzard Entertainment\World of Warcraft`,
		`SOFTWARE\Blizzard Entertainment\World of Warcraft`,
	} {
		if k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE); err == nil {
			if v, _, err := k.GetStringValue("InstallPath"); err == nil {
				out = append(out, v) // usually ...\World of Warcraft\_retail_\
			}
			k.Close()
		}
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\World of Warcraft`, registry.QUERY_VALUE); err == nil {
		if v, _, err := k.GetStringValue("InstallLocation"); err == nil {
			out = append(out, v)
		}
		k.Close()
	}
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = `C:\ProgramData`
	}
	out = append(out, pathsInProductDB(filepath.Join(programData, "Battle.net", "Agent", "product.db"))...)
	return append(out, commonWindowsPaths()...)
}
