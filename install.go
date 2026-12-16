package main

// Installing and uninstalling. The system-specific parts (Settings → Apps entry, shortcuts, the
// startup entry, removing the running program) are in install_<os>.go; this file has what every
// system shares: the uninstall plan, removing Hindsight's files from the WoW folders, and the
// window's install and uninstall pages.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// InstallInfo says where Hindsight is installed on this computer.
type InstallInfo struct {
	Installed  bool   `json:"installed"`
	Dir        string `json:"dir,omitempty"`
	Exe        string `json:"exe,omitempty"`
	Version    string `json:"version,omitempty"`    // the installed copy's version
	Running    string `json:"running"`              // this program
	Here       bool   `json:"here"`                 // the running program is the installed one
	DefaultDir string `json:"defaultDir,omitempty"` // where a new install goes
}

// removal is one thing uninstalling removes. later: removed after Hindsight has exited (the running
// program itself, and the data of a window that may still be closing).
type removal struct {
	Path  string `json:"path"`
	What  string `json:"what"`
	later bool
	run   func() error
}

type removalResult struct {
	Path  string `json:"path"`
	What  string `json:"what"`
	Done  bool   `json:"done"`
	Later bool   `json:"later,omitempty"`
	Error string `json:"error,omitempty"`
}

// copyFile copies src over dst through a temporary file next to it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// savedDataFiles lists the addon's own saved data in one WoW folder: the account-wide file (whose
// outbox this app reads) and each character's, with WoW's .bak copies.
func savedDataFiles(root string) []string {
	var out []string
	for _, pattern := range []string{
		filepath.Join(root, "WTF", "Account", "*", "SavedVariables", "Hindsight.lua"),
		filepath.Join(root, "WTF", "Account", "*", "*", "*", "SavedVariables", "Hindsight.lua"),
	} {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			out = append(out, m)
			if exists(m + ".bak") {
				out = append(out, m+".bak")
			}
		}
	}
	return out
}

// The system parts of uninstalling: the registry, shortcuts, the startup entry, and removing the
// program after exit. Tests replace them so they can never touch the computer running them.
var (
	registrations   = platformRegistrations
	removeAfterExit = removeLater
)

// uninstallPlan lists everything uninstalling removes, in the order it's done: first what would
// start Hindsight again, then its files in the WoW folders, its settings, and last the program.
// addon also removes the Hindsight addon; data also removes the addon's saved data in WoW.
func (a *App) uninstallPlan(addon, data bool) []removal {
	plan := registrations()

	// Give the server back this computer's claim on each install it uploads for: a reinstall can't
	// have the token, so it could never upload for them again otherwise.
	installs := make([]string, 0, len(a.state.Tokens))
	for inst := range a.state.Tokens {
		installs = append(installs, inst)
	}
	sort.Strings(installs)
	client := a.syncer.client
	for _, inst := range installs {
		token := a.state.Tokens[inst]
		plan = append(plan, removal{
			Path: "Install " + inst + " on " + client.base,
			What: "This computer's claim on your Hindsight install, given back to the server so a reinstall can upload again",
			run: func() error {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := client.Release(ctx, inst, token); err != nil {
					return fmt.Errorf("the server couldn't be told (%v): after reinstalling, uploads need a reset", err)
				}
				return nil
			},
		})
	}

	for _, f := range a.Snapshot().Folders {
		addonDir := filepath.Join(f.Path, "Interface", "AddOns", "Hindsight")
		switch {
		case addon && exists(addonDir):
			plan = append(plan, removal{Path: addonDir, What: "The Hindsight addon", run: func() error { return os.RemoveAll(addonDir) }})
		default:
			marker := filepath.Join(addonDir, "Data", "Uploader.lua")
			if exists(marker) {
				plan = append(plan, removal{Path: marker, What: "The note in the addon saying this app runs here (the addon then shares through other players)",
					run: func() error { return os.Remove(marker) }})
			}
		}
		if data {
			for _, file := range savedDataFiles(f.Path) {
				plan = append(plan, removal{Path: file, What: "The addon's saved data (your quest history and records not uploaded yet)",
					run: func() error { return os.Remove(file) }})
			}
		}
	}

	dir := a.dir
	if exists(dir) && strings.EqualFold(filepath.Base(dir), "Hindsight") {
		plan = append(plan, removal{Path: dir, What: "Its settings, log, downloaded crowd data, server tokens and the copy of the last upload",
			run: func() error { return os.RemoveAll(dir) }})
	}
	return append(plan, platformProgram()...)
}

// uninstall removes everything in the plan. Nothing syncs or writes once it starts. The program
// itself is removed after Hindsight exits.
func (a *App) uninstall(addon, data bool) []removalResult {
	a.removing.Store(true)
	a.log.Printf("uninstalling (addon too: %v, saved data too: %v)", addon, data)
	a.logFile.Close() // the log is in the settings folder, which is being removed
	plan := a.uninstallPlan(addon, data)
	var later []string
	results := make([]removalResult, 0, len(plan))
	for _, item := range plan {
		res := removalResult{Path: item.Path, What: item.What}
		switch {
		case item.later:
			later = append(later, item.Path)
			res.Later = true
		case item.run != nil:
			if err := item.run(); err != nil && !errors.Is(err, os.ErrNotExist) {
				res.Error = err.Error()
			} else {
				res.Done = true
			}
		}
		results = append(results, res)
	}
	a.cleanupLater = later
	return results
}

// ---------------------------------------------------------------------------
// The window's install and uninstall pages.

func (u *UI) installInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"install": currentInstall(), "supports": platformSupports()})
}

func (u *UI) install(w http.ResponseWriter, r *http.Request) {
	if !platformSupports().Install {
		writeError(w, http.StatusBadRequest, errors.New("installing isn't available on this system yet"))
		return
	}
	var body struct {
		Dir          string `json:"dir"`
		StartAtLogin bool   `json:"startAtLogin"`
		Sharing      *bool  `json:"sharing"` // the install page's choice; missing means on
	}
	if err := readBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	exe, err := installSelf(body.Dir, body.StartAtLogin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	a := u.app
	_ = a.do(func() {
		a.state.AutostartSet = true // asked: never set up again by itself
		a.state.NoSharing = body.Sharing != nil && !*body.Sharing
		a.saveState()
	})
	if samePath(exe, runningExe()) {
		// Already where it belongs (a Mac app dragged into Applications): nothing to hand over.
		a.setup.Store(false)
		a.log.Printf("set up in %s", filepath.Dir(exe))
		writeJSON(w, map[string]any{"ok": true, "exe": exe, "here": true})
		return
	}
	a.log.Printf("installed into %s", filepath.Dir(exe))
	writeJSON(w, map[string]any{"ok": true, "exe": exe})
	go a.handover(exe)
}

// handover starts the installed copy and ends this one. The installed copy takes over the window's
// address, so the open window carries on.
func (a *App) handover(exe string) {
	time.Sleep(400 * time.Millisecond) // let the answer reach the window
	a.ui.Close()
	a.releaseLock()
	if err := exec.Command(exe, "-handover").Start(); err != nil {
		a.log.Printf("starting the installed copy: %v", err)
	}
	a.quit()
}

func (u *UI) uninstallPlan(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var plan []removal
	if err := u.app.do(func() { plan = u.app.uninstallPlan(q.Get("addon") == "1", q.Get("data") == "1") }); err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, map[string]any{"items": plan, "folders": len(u.app.Snapshot().Folders)})
}

func (u *UI) uninstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Addon bool `json:"addon"`
		Data  bool `json:"data"`
	}
	if err := readBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var results []removalResult
	if err := u.app.do(func() { results = u.app.uninstall(body.Addon, body.Data) }); err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, map[string]any{"results": results})
	go func() {
		time.Sleep(6 * time.Second) // time to read the result
		u.app.window.Close()
		removeAfterExit(u.app.cleanupLater)
		u.app.quit()
	}()
}
