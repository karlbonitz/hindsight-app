package main

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// App runs the sync loop and answers the tray and the app window.
//
// Everything that reads or changes the saved state runs on the loop's goroutine: the window asks
// for it with do(), or queues a sync with request(). The window reads a snapshot the loop
// publishes after every pass and every change, so it never waits on a sync in progress.
type App struct {
	opts      options
	dir       string // the settings folder (state, log, crowd cache)
	syncer    *Syncer
	state     *State
	statePath string
	logPath   string
	logFile   *logFile
	log       *log.Logger
	activity  *activity
	interval  time.Duration

	updater         *Updater
	lastUpdateCheck time.Time
	recheckSoon     atomic.Bool
	updateMu        sync.Mutex
	updateStatus    string

	requests     chan request
	setup        atomic.Bool  // not installed yet: the window shows the install page and nothing syncs
	removing     atomic.Bool  // uninstalling: nothing syncs or writes anymore
	lastSeen     atomic.Int64 // when the window last asked for the status (Unix seconds)
	quit         func()
	releaseLock  func()   // lets go of the single-instance lock (before handing over to another copy)
	cleanupLater []string // what uninstalling removes after Hindsight exits

	ui     *UI
	window *Window

	mu       sync.Mutex
	snap     snapshot
	navigate string // a page the window should switch to (consumed by the next status read)
}

type request struct {
	kind string // "sync", "upload", "crowd", "update" or "do"
	fn   func()
	done chan struct{}
}

// snapshot is what the window shows that comes from the saved state.
type snapshot struct {
	Folders    []FolderInfo `json:"folders"`
	Hidden     []string     `json:"hidden"` // found automatically but taken off the list
	Paused     bool         `json:"paused"`
	AutoUpdate bool         `json:"autoUpdate"`
	Sharing    bool         `json:"sharing"`
}

const (
	firstUpdateCheck = time.Minute // after starting
	updateEvery      = 6 * time.Hour
)

func (a *App) UpdateStatus() string {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	return a.updateStatus
}

func (a *App) setUpdateStatus(s string) {
	a.updateMu.Lock()
	a.updateStatus = s
	a.updateMu.Unlock()
}

// request queues a sync ("sync", "upload", "crowd") or an update check; false if the queue is full.
func (a *App) request(kind string) bool {
	select {
	case a.requests <- request{kind: kind}:
		return true
	default:
		return false
	}
}

// do runs fn on the loop's goroutine and waits for it (a sync in progress finishes first).
func (a *App) do(fn func()) error {
	req := request{kind: "do", fn: fn, done: make(chan struct{})}
	select {
	case a.requests <- req:
	case <-time.After(30 * time.Second):
		return errors.New("Hindsight is busy, try again in a moment")
	}
	select {
	case <-req.done:
		return nil
	case <-time.After(3 * time.Minute):
		return errors.New("Hindsight is busy, try again in a moment")
	}
}

func (a *App) Snapshot() snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snap
}

// publish refreshes the snapshot. Loop goroutine only.
func (a *App) publish() {
	folders := []FolderInfo{}
	for _, r := range a.syncer.roots {
		folders = append(folders, DescribeRoot(r, a.state))
	}
	snap := snapshot{
		Folders:    folders,
		Hidden:     append([]string{}, a.state.Ignored...),
		Paused:     a.state.Paused,
		AutoUpdate: !a.state.NoAutoUpdate,
		Sharing:    !a.state.NoSharing,
	}
	a.mu.Lock()
	a.snap = snap
	a.mu.Unlock()
}

func (a *App) saveState() {
	if err := a.state.save(a.statePath); err != nil {
		a.log.Printf("saving settings: %v", err)
	}
}

// autoSyncOff: no automatic passes while paused, before installing, or while uninstalling.
func (a *App) autoSyncOff() bool { return a.state.Paused || a.setup.Load() || a.removing.Load() }

// loop syncs every interval until ctx ends, and runs what the tray and window ask for. After a
// failure (server down, no network) it waits longer, up to 5 minutes, so it never hammers the server.
func (a *App) loop(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	force := true
	failures := 0
	a.publish()
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-a.requests:
			a.handle(ctx, req)
			a.publish() // before answering, so the caller reads the new snapshot
			if req.done != nil {
				close(req.done)
			}
			continue
		case <-timer.C:
		}

		wait := a.interval
		if !a.autoSyncOff() {
			err := a.pass(ctx, func(c context.Context) error { return a.syncer.RunOnce(c, force) })
			force = false
			var rejected *RejectedError
			if err != nil && !errors.As(err, &rejected) {
				failures++
				wait = min(a.interval*time.Duration(1<<min(failures, 5)), 5*time.Minute)
				a.log.Printf("sync problem (retrying in %s): %v", wait.Round(time.Second), err)
			} else {
				failures = 0
			}
		}
		if !a.setup.Load() && !a.removing.Load() {
			if a.lastUpdateCheck.IsZero() || a.recheckSoon.Swap(false) {
				a.lastUpdateCheck = time.Now().Add(firstUpdateCheck - updateEvery)
			}
			if time.Since(a.lastUpdateCheck) >= updateEvery {
				a.checkUpdate(ctx, false)
			}
		}
		a.publish()
		timer.Reset(wait)
	}
}

func (a *App) pass(ctx context.Context, run func(context.Context) error) error {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return run(runCtx)
}

// handle runs one request from the tray or the window. Asked-for syncs run even while paused.
func (a *App) handle(ctx context.Context, req request) {
	if req.kind != "do" && (a.setup.Load() || a.removing.Load()) {
		return
	}
	var err error
	switch req.kind {
	case "sync":
		a.log.Printf("sync asked for")
		err = a.pass(ctx, func(c context.Context) error { return a.syncer.RunOnce(c, true) })
	case "upload":
		a.log.Printf("upload asked for")
		err = a.pass(ctx, a.syncer.RunUpload)
	case "crowd":
		a.log.Printf("crowd data download asked for")
		err = a.pass(ctx, a.syncer.RunCrowd)
	case "update":
		a.checkUpdate(ctx, true)
	case "do":
		req.fn()
	}
	if err != nil {
		a.log.Printf("sync problem: %v", err)
	}
}

// checkUpdate installs a newer signed release, then restarts into it. Asked for from the window,
// it runs even with automatic updates off.
func (a *App) checkUpdate(ctx context.Context, asked bool) {
	if a.updater == nil || version == "dev" || (a.state.NoAutoUpdate && !asked) {
		if asked && version == "dev" {
			a.setUpdateStatus("Development build: no updates")
		}
		return
	}
	a.lastUpdateCheck = time.Now()
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	newVersion, err := a.updater.Check(checkCtx)
	switch {
	case errors.Is(err, ErrUpToDate):
		a.setUpdateStatus("Up to date (checked " + time.Now().Format("15:04") + ")")
	case err != nil:
		a.log.Printf("update check: %v", err)
		a.setUpdateStatus("Update check failed")
	default:
		a.setUpdateStatus("Updating to " + newVersion + "...")
		if a.updater.Restart != nil {
			if err := a.updater.Restart(a.updater.exe); err != nil {
				a.log.Printf("starting %s: %v (it runs from the next start)", newVersion, err)
				a.setUpdateStatus(newVersion + " installed: restart Hindsight to use it")
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Settings changed in the window (each runs on the loop's goroutine through do).

func (a *App) setPaused(on bool) {
	a.state.Paused = on
	a.saveState()
	if on {
		a.log.Printf("automatic syncing paused")
	} else {
		a.log.Printf("automatic syncing resumed")
	}
}

// setSharing switches uploading on or off. Off, the next pass removes the note in the addon.
func (a *App) setSharing(on bool) {
	a.state.NoSharing = !on
	a.saveState()
	if on {
		a.log.Printf("sharing switched on: finished quests are uploaded again")
	} else {
		a.log.Printf("sharing switched off: nothing is uploaded, crowd data still comes down")
	}
	a.request("sync")
}

func (a *App) setAutoUpdate(on bool) {
	a.state.NoAutoUpdate = !on
	a.saveState()
	if on {
		a.recheckSoon.Store(true)
	}
}

// applyRoots finds the WoW folders again with the player's choices and starts watching them.
func (a *App) applyRoots() {
	roots := ResolveRoots(a.opts.wow, a.state)
	if len(roots) > 0 {
		a.state.WoWPath = filepath.Dir(roots[0])
	}
	a.syncer.SetRoots(roots)
	if len(roots) == 0 {
		a.log.Printf("no WoW Forever folder to watch: add yours in the Game folders page")
	}
	for _, r := range roots {
		a.log.Printf("watching %s", r)
	}
	a.saveState()
}

func (a *App) addFolder(root string) {
	if !slices.ContainsFunc(a.state.Folders, func(f string) bool { return strings.EqualFold(f, root) }) {
		a.state.Folders = append(a.state.Folders, root)
	}
	a.state.Ignored = slices.DeleteFunc(a.state.Ignored, func(f string) bool { return strings.EqualFold(f, root) })
	a.log.Printf("folder added: %s", root)
	a.applyRoots()
}

func (a *App) removeFolder(root string) {
	a.state.Folders = slices.DeleteFunc(a.state.Folders, func(f string) bool {
		r, ok := foreverRoot(f)
		return strings.EqualFold(f, root) || (ok && strings.EqualFold(r, root))
	})
	// Found automatically, it would come back on its own: remember it was taken off the list.
	if !slices.ContainsFunc(a.state.Ignored, func(f string) bool { return strings.EqualFold(f, root) }) {
		a.state.Ignored = append(a.state.Ignored, root)
	}
	a.log.Printf("folder removed: %s", root)
	a.applyRoots()
}

func (a *App) unhideFolders() {
	a.state.Ignored = nil
	a.log.Printf("looking for WoW folders again, including ones taken off the list")
	a.applyRoots()
}

// ---------------------------------------------------------------------------
// The window

// Navigate asks an open window to switch to page, and returns it once.
func (a *App) takeNavigate() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.navigate
	a.navigate = ""
	return p
}

// ShowWindow opens the app window (or brings it forward) on page ("" for the overview).
func (a *App) ShowWindow(page string) {
	if a.ui == nil || a.window == nil {
		return
	}
	a.mu.Lock()
	a.navigate = page
	a.mu.Unlock()
	a.window.Open(a.ui.URL(page))
}
