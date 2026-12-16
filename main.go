// Hindsight desktop app: sends the Hindsight addon's anonymous quest records to the Hindsight
// server after you log out or /reload, and keeps the addon's crowd data up to date. Its window
// shows what it does: status, sync buttons, a preview of exactly what would be sent, the WoW
// folders it watches, settings, what it reads and writes, and an uninstall that removes everything.
//
// It only ever reads the Hindsight addon's own saved variables (HindsightDB.outbox), and only
// writes the addon's Data/Crowd.lua and Data/Uploader.lua. Nothing else on the computer is read or sent.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"time"
)

var version = "dev" // set at build time: -ldflags "-X main.version=..."

const defaultServer = "https://hindsight.fragfestgaming.com"
const statusPageURL = defaultServer

type options struct {
	server     string
	wow        string
	once       bool
	dryRun     bool
	console    bool
	background bool // started when you sign in: tray only, no window
	handover   bool // started by the installer: the window that's already open carries on
	uninstall  bool // from Settings → Apps: show the uninstall page
	interval   time.Duration
}

func parseFlags() options {
	var o options
	flag.StringVar(&o.server, "server", envOr("HINDSIGHT_SERVER", defaultServer), "Hindsight server address")
	flag.StringVar(&o.wow, "wow", os.Getenv("HINDSIGHT_WOW"), `World of Warcraft folder (e.g. "C:\Program Files (x86)\World of Warcraft"); found automatically if empty`)
	flag.BoolVar(&o.once, "once", false, "sync once and exit")
	flag.BoolVar(&o.dryRun, "dry-run", false, "show what would be uploaded, without sending or downloading anything")
	flag.BoolVar(&o.console, "console", false, "run in this terminal instead of the system tray")
	flag.BoolVar(&o.background, "background", false, "start in the tray without opening the window (used when starting at sign-in)")
	flag.BoolVar(&o.handover, "handover", false, "started by the installer (internal)")
	flag.BoolVar(&o.uninstall, "uninstall", false, "open the uninstall page")
	flag.DurationVar(&o.interval, "interval", 10*time.Second, "how often to look for new saved variables")
	showVersion := flag.Bool("version", false, "print the version and exit")
	_ = flag.CommandLine.Parse(stripPSN(os.Args[1:]))
	if *showVersion {
		fmt.Println("Hindsight", version)
		os.Exit(0)
	}
	return o
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// logFile is the log file, which uninstalling closes before removing the settings folder.
type logFile struct {
	mu sync.Mutex
	f  *os.File
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return len(p), nil
	}
	return l.f.Write(p)
}

func (l *logFile) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

// openLog writes to uploader.log in the settings folder (trimmed when it grows past 1 MB), to the
// window's activity feed, and to the terminal too when there is one.
func openLog(dir string, toTerminal bool, feed *activity) (*log.Logger, *logFile, string) {
	path := filepath.Join(dir, "uploader.log")
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		_ = os.Rename(path, path+".old")
	}
	lf := &logFile{}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		lf.f = f
	}
	writers := []io.Writer{lf, feed}
	if toTerminal {
		writers = append(writers, os.Stderr)
	}
	return log.New(io.MultiWriter(writers...), "", log.LstdFlags), lf, path
}

// saveLastUpload keeps the exact body of the last upload the server accepted, for the window.
func saveLastUpload(dir, server string, body []byte) {
	wrapped := fmt.Sprintf("{\"sentAt\":%q,\"to\":%q,\"body\":%s}", time.Now().Format(time.RFC3339), server+"/api/v1/upload", body)
	_ = writeFileAtomic(lastUploadPath(dir), []byte(wrapped))
}

// used: this computer ran the uploader before installing was a thing (0.4.0 and older).
func (s *State) used() bool {
	return s.TotalUploaded > 0 || s.AutostartSet || len(s.Tokens) > 0 || !s.LastUpload.IsZero() || s.CrowdBuild > 0
}

func main() {
	o := parseFlags()
	dir, err := appDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "can't create the Hindsight settings folder:", err)
		os.Exit(1)
	}
	headless := o.once || o.dryRun || o.console
	page := ""
	if o.uninstall {
		page = "uninstall"
	}

	// Already running: show its window instead (the Start menu shortcut, Uninstall in Settings → Apps).
	if !headless && askRunning(dir, page) {
		return
	}

	feed := newActivity(300)
	logger, lf, logPath := openLog(dir, headless || !hasTray, feed)
	logger.Printf("Hindsight %s starting (server %s)", version, o.server)
	cleanupOldVersion()
	updatedFrom := os.Getenv("HINDSIGHT_UPDATED_FROM")
	if updatedFrom != "" {
		logger.Printf("updated from %s", updatedFrom)
		os.Unsetenv("HINDSIGHT_UPDATED_FROM")
	}

	releaseLock := func() {}
	if !headless {
		release, ok := singleInstance()
		if !ok {
			// Another copy is starting up: give its window server a moment, then ask again.
			time.Sleep(2 * time.Second)
			if !askRunning(dir, page) {
				logger.Printf("already running: exiting")
			}
			return
		}
		var once sync.Once
		releaseLock = func() { once.Do(release) }
		defer releaseLock()

		// Installed in another folder (this is the download, started again): run the installed
		// copy instead, after updating it if this one is newer.
		if info := currentInstall(); info.Installed && !info.Here {
			if newerVersion(version, info.Version) {
				if err := copyFile(info.Running, info.Exe); err != nil {
					logger.Printf("updating the installed copy: %v", err)
				} else {
					logger.Printf("updated the installed copy in %s to %s", info.Dir, version)
				}
			}
			releaseLock()
			args := []string{}
			if o.uninstall {
				args = append(args, "-uninstall")
			}
			if err := exec.Command(info.Exe, args...).Start(); err == nil {
				return
			}
			logger.Printf("starting the installed copy: %v (running this one)", err)
			if release, ok := singleInstance(); ok {
				releaseLock = release
			}
		}
	}

	state, err := loadState(filepath.Join(dir, "state.json"))
	if err != nil {
		logger.Fatalf("reading state: %v", err)
	}
	roots := ResolveRoots(o.wow, state)
	if len(roots) == 0 {
		logger.Printf("WoW Forever not found: add your WoW folder in the window's Game folders page")
	} else {
		for _, r := range roots {
			logger.Printf("watching %s", r)
		}
		state.WoWPath = filepath.Dir(roots[0])
	}

	client := NewClient(o.server)
	syncer := NewSyncer(client, state, dir, roots, logger)
	syncer.dryRun = o.dryRun

	if o.once || o.dryRun {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		before := state.TotalUploaded
		if err := syncer.RunOnce(ctx, true); err != nil {
			logger.Printf("sync: %v", err)
			os.Exit(1)
		}
		st := syncer.Status()
		logger.Printf("done: %d new records uploaded, %d all time, crowd data build %d", st.TotalUploaded-before, st.TotalUploaded, st.CrowdBuild)
		return
	}
	client.Sent = func(body []byte) { saveLastUpload(dir, o.server, body) }

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, quit := context.WithCancel(ctx)
	defer quit()
	app := &App{
		opts: o, dir: dir, syncer: syncer, state: state, statePath: filepath.Join(dir, "state.json"),
		logPath: logPath, logFile: lf, log: logger, activity: feed, interval: o.interval,
		requests: make(chan request, 8), quit: quit, releaseLock: releaseLock,
	}
	if updatedFrom != "" {
		app.updateStatus = "Updated from " + updatedFrom
	}
	if u, err := newUpdater(syncer.client, logger); err == nil {
		app.updater = u
		// After an update: let go of the single-instance lock and the window's address, start the
		// new version with the same arguments, and end this one.
		u.Restart = func(exe string) error {
			app.ui.Close()
			releaseLock()
			cmd := exec.Command(exe, os.Args[1:]...)
			cmd.Env = append(os.Environ(), "HINDSIGHT_UPDATED_FROM="+version)
			if err := cmd.Start(); err != nil {
				return err
			}
			quit()
			return nil
		}
	}

	if !o.console {
		app.prepareInstall()
	}

	prev, _ := readInstance(dir)
	if ui, err := startUI(app, prev); err != nil {
		logger.Printf("the window can't start: %v", err)
	} else {
		app.ui = ui
	}
	app.window = newWindow(logger)

	switch {
	case app.setup.Load():
		app.ShowWindow("install")
		go app.closeWhenAbandoned(ctx)
	case !o.background && !o.handover && updatedFrom == "" && !o.console:
		app.ShowWindow(page)
	}

	if o.console || !hasTray {
		app.loop(ctx)
		return
	}
	runTray(ctx, app)
}

// closeWhenAbandoned ends a copy that was never installed once its window has been closed for a
// while (the page asks for its status every two seconds while it's open).
func (a *App) closeWhenAbandoned(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
		seen := a.lastSeen.Load()
		if a.setup.Load() && seen != 0 && time.Since(time.Unix(seen, 0)) > 30*time.Second {
			a.log.Printf("the install window was closed without installing: exiting")
			a.quit()
			return
		}
	}
}
