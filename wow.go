package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Finding WoW Forever: a folder named _forever_ inside the World of Warcraft folder,
// holding WTF (saved variables) and Interface (addons).

// foreverRoot turns a candidate path (the WoW folder, the _forever_ folder, or a _retail_ folder
// next to it) into the _forever_ folder, if it exists.
func foreverRoot(candidate string) (string, bool) {
	candidate = strings.TrimSpace(strings.Trim(candidate, `"`))
	if candidate == "" {
		return "", false
	}
	clean := filepath.Clean(candidate)
	options := []string{clean}
	if filepath.Base(clean) != "_forever_" {
		options = []string{
			filepath.Join(clean, "_forever_"),
			filepath.Join(filepath.Dir(clean), "_forever_"), // given _retail_ or _classic_
		}
	}
	for _, dir := range options {
		if isDir(filepath.Join(dir, "WTF")) || isDir(filepath.Join(dir, "Interface")) {
			return dir, true
		}
	}
	return "", false
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// discoverCandidates lists the places WoW is usually installed. Tests replace it so they can never
// find (and touch) a real WoW install on the computer running them.
var discoverCandidates = platformCandidates

// FindForeverRoots returns every WoW Forever folder found, the override first.
func FindForeverRoots(override, remembered string) []string {
	candidates := []string{override, remembered}
	candidates = append(candidates, discoverCandidates()...)
	seen := map[string]bool{}
	var roots []string
	for _, c := range candidates {
		root, ok := foreverRoot(c)
		if !ok {
			continue
		}
		key := strings.ToLower(root)
		if seen[key] {
			continue
		}
		seen[key] = true
		roots = append(roots, root)
		if override != "" {
			break // an explicit path means "only this one"
		}
	}
	return roots
}

// Battle.net's product.db lists install folders. It's protobuf, but the paths are plain text in it.
var installPathRe = regexp.MustCompile(`[A-Za-z]:[\\/][^\x00-\x1f"<>|*?]{0,200}?World of Warcraft`)

func pathsInProductDB(path string) []string { return pathsInProductDBWith(path, installPathRe) }

func pathsInProductDBWith(path string, re *regexp.Regexp) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, m := range re.FindAll(data, -1) {
		out = append(out, filepath.FromSlash(string(m)))
	}
	return out
}

// Usual install folders on each drive.
func commonWindowsPaths() []string {
	var out []string
	for _, drive := range "CDEFGH" {
		d := string(drive) + `:\`
		for _, rel := range []string{
			`Program Files (x86)\World of Warcraft`,
			`Program Files\World of Warcraft`,
			`World of Warcraft`,
			`Games\World of Warcraft`,
			`Blizzard\World of Warcraft`,
			`Battle.net\World of Warcraft`,
		} {
			out = append(out, d+rel)
		}
	}
	return out
}

// ResolveRoots is FindForeverRoots with the player's own choices from the app window: folders they
// added come first, and folders they took off the list are skipped (unless they added them again).
func ResolveRoots(override string, st *State) []string {
	if override != "" {
		return FindForeverRoots(override, "")
	}
	ignored := map[string]bool{}
	for _, p := range st.Ignored {
		ignored[strings.ToLower(filepath.Clean(p))] = true
	}
	added := map[string]bool{}
	seen := map[string]bool{}
	var roots []string
	keep := func(root string) {
		key := strings.ToLower(root)
		if seen[key] || (ignored[key] && !added[key]) {
			return
		}
		seen[key] = true
		roots = append(roots, root)
	}
	for _, f := range st.Folders {
		if root, ok := foreverRoot(f); ok {
			added[strings.ToLower(root)] = true
			keep(root)
		}
	}
	for _, root := range FindForeverRoots("", st.WoWPath) {
		keep(root)
	}
	return roots
}

// FolderInfo describes a WoW Forever folder for the app window.
type FolderInfo struct {
	Path         string   `json:"path"`
	Manual       bool     `json:"manual"`       // added by the player
	Addon        bool     `json:"addon"`        // the Hindsight addon is installed here
	AddonVersion string   `json:"addonVersion"` // from its .toc
	Accounts     []string `json:"accounts"`     // WTF\Account folders with Hindsight saved variables
}

var tocVersionRe = regexp.MustCompile(`(?m)^##\s*Version:\s*(\S+)`)

func DescribeRoot(root string, st *State) FolderInfo {
	info := FolderInfo{Path: root, Accounts: []string{}}
	for _, f := range st.Folders {
		if r, ok := foreverRoot(f); ok && strings.EqualFold(r, root) {
			info.Manual = true
		}
	}
	if toc, err := os.ReadFile(filepath.Join(root, "Interface", "AddOns", "Hindsight", "Hindsight.toc")); err == nil {
		info.Addon = true
		if m := tocVersionRe.FindSubmatch(toc); m != nil {
			info.AddonVersion = string(m[1])
		}
	}
	for _, f := range accountFiles([]string{root}) {
		// <root>\WTF\Account\<account>\SavedVariables\Hindsight.lua
		info.Accounts = append(info.Accounts, filepath.Base(filepath.Dir(filepath.Dir(f))))
	}
	return info
}

// CheckFolder says whether a folder the player picked is (or holds) WoW Forever, and which folder
// Hindsight would use. It explains what's wrong otherwise.
func CheckFolder(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("pick a folder first")
	}
	if !isDir(strings.Trim(strings.TrimSpace(path), `"`)) {
		return "", errors.New("that folder doesn't exist")
	}
	root, ok := foreverRoot(path)
	if !ok {
		return "", errors.New(`no WoW Forever here: pick your "World of Warcraft" folder or the "_forever_" folder inside it`)
	}
	return root, nil
}
