package main

// The app window's server. The window is a page built into this program, served only on
// 127.0.0.1 and only to whoever holds the random key (the window gets it in its address).
// Requests that come from anything else, such as a website open in the player's browser, are
// refused: a wrong Host header (DNS rebinding) or a missing key gets 403.

import (
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed ui
var uiFiles embed.FS

const keyHeader = "X-Hindsight-Key"

// setStartAtLogin switches starting at sign-in (replaced in tests).
var setStartAtLogin = setAutostart

type UI struct {
	app  *App
	ln   net.Listener
	srv  *http.Server
	port int
	key  string
}

func randomKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// startUI listens on 127.0.0.1, on the previous run's port if it's free again (an open window then
// keeps working), and records where in instance.json.
func startUI(app *App, prev instanceInfo) (*UI, error) {
	key := prev.Key
	if len(key) < 32 {
		key = randomKey()
	}
	var ln net.Listener
	var err error
	if prev.Port > 0 {
		for i := 0; i < 20; i++ { // the previous run may still be letting go of it
			if ln, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(prev.Port)); err == nil {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	if ln == nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return nil, err
		}
	}
	u := &UI{app: app, ln: ln, port: ln.Addr().(*net.TCPAddr).Port, key: key}
	u.srv = &http.Server{Handler: u.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = u.srv.Serve(ln) }()
	if err := writeInstance(app.dir, instanceInfo{PID: os.Getpid(), Port: u.port, Key: key, Version: version}); err != nil {
		app.log.Printf("recording the window address: %v", err)
	}
	return u, nil
}

// Close stops serving (before handing over to an installed or updated copy).
func (u *UI) Close() {
	if u != nil && u.srv != nil {
		_ = u.srv.Close()
	}
}

// URL opens the window on page. The key is in the fragment, so it's never sent in a request.
func (u *UI) URL(page string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/#key=%s&page=%s", u.port, u.key, page)
}

func (u *UI) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(uiFiles, "ui")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /icon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		_, _ = w.Write(trayIcon())
	})

	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, u.guard(h)) }
	api("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"version": version, "pid": os.Getpid()})
	})
	api("GET /api/status", u.status)
	api("POST /api/show", u.show)
	api("POST /api/sync", u.sync)
	api("GET /api/preview", u.preview)
	api("GET /api/last-upload", u.lastUpload)
	api("POST /api/folders", u.folders)
	api("GET /api/browse", u.browse)
	api("POST /api/settings", u.settings)
	api("GET /api/trust", u.trust)
	api("GET /api/log", u.logText)
	api("POST /api/open", u.open)
	api("GET /api/install", u.installInfo)
	api("POST /api/install", u.install)
	api("GET /api/uninstall", u.uninstallPlan)
	api("POST /api/uninstall", u.uninstall)
	api("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"ok": true})
		go func() {
			time.Sleep(300 * time.Millisecond)
			u.app.log.Printf("quit from the window")
			u.app.quit()
		}()
	})
	return u.headers(mux)
}

// headers: refuse other hosts (DNS rebinding), keep the page from being framed or cached.
func (u *UI) headers(next http.Handler) http.Handler {
	want := "127.0.0.1:" + strconv.Itoa(u.port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != want {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// guard: API calls need the key. A browser never adds this header across origins without a
// preflight, which this server doesn't answer, so other pages can't make these calls.
func (u *UI) guard(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(keyHeader) != u.key {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func readBody(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(v)
}

// ---------------------------------------------------------------------------

type supports struct {
	Install      bool `json:"install"`      // installs itself (Settings → Apps entry, shortcut)
	StartAtLogin bool `json:"startAtLogin"` // can start when you sign in
	Tray         bool `json:"tray"`         // keeps running in the tray with the window closed
}

// friendlyError says what a sync problem means, in plain words. The window offers the original too.
func friendlyError(err string) string {
	low := strings.ToLower(err)
	switch {
	case err == "":
		return ""
	case strings.Contains(low, "x509") || strings.Contains(low, "certificate"):
		return "The Hindsight server's certificate isn't valid right now, so Hindsight won't send it anything. It tries again by itself."
	case strings.Contains(low, "no such host"):
		return "Can't find the Hindsight server. Is this computer online? Hindsight tries again by itself."
	case strings.Contains(low, "connection refused") || strings.Contains(low, "connectex") || strings.Contains(low, "timeout") ||
		strings.Contains(low, "deadline exceeded") || strings.Contains(low, "eof") || strings.Contains(low, "http 5"):
		return "Can't reach the Hindsight server right now. Hindsight tries again by itself."
	case strings.Contains(low, "rate limiting") || strings.Contains(low, "too many"):
		return "The Hindsight server asked for a break. Hindsight tries again a bit later."
	case strings.Contains(low, "registered to another uploader"):
		return "The server says this WoW account's records come from another copy of this app (on another computer, or before a reinstall), so it won't take them from this one. " +
			"Meanwhile the addon asks you in game to send them with /hs send. If Hindsight doesn't run anywhere else, ask on the Hindsight website to have it reset."
	case strings.Contains(low, "sends its records from the website"):
		return "The server takes this WoW account's records only by code from the website (/hs send in game), and the addon's key this app showed doesn't match. " +
			"Make sure the Hindsight addon is up to date; if it is, ask on the Hindsight website to have it reset."
	case strings.Contains(low, "blocked"):
		return "The server doesn't accept uploads from this install."
	}
	return err
}

type uiStatus struct {
	Version       string      `json:"version"`
	OS            string      `json:"os"`
	Server        string      `json:"server"`
	Setup         bool        `json:"setup"`
	Navigate      string      `json:"navigate,omitempty"`
	Busy          bool        `json:"busy"`
	Err           string      `json:"error,omitempty"`       // in plain words
	ErrDetail     string      `json:"errorDetail,omitempty"` // as it happened
	LastSync      *time.Time  `json:"lastSync,omitempty"`
	LastUpload    *time.Time  `json:"lastUpload,omitempty"`
	LastUploaded  int         `json:"lastUploaded"`
	TotalUploaded int64       `json:"totalUploaded"`
	StatsLinks    []string    `json:"statsLinks"` // each account's private stats page
	CrowdBuild    int         `json:"crowdBuild"`
	StartAtLogin  bool        `json:"startAtLogin"`
	UpdateStatus  string      `json:"updateStatus,omitempty"`
	Supports      supports    `json:"supports"`
	Install       InstallInfo `json:"install"`
	WowOverride   string      `json:"wowOverride,omitempty"` // started with -wow: folders are fixed
	Activity      []string    `json:"activity"`
	snapshot
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (u *UI) status(w http.ResponseWriter, r *http.Request) {
	a := u.app
	a.lastSeen.Store(time.Now().Unix())
	st := a.syncer.Status()
	writeJSON(w, uiStatus{
		Version:       version,
		OS:            runtime.GOOS,
		Server:        a.syncer.client.base,
		Setup:         a.setup.Load(),
		Navigate:      a.takeNavigate(),
		Busy:          st.Busy,
		Err:           friendlyError(st.Err),
		ErrDetail:     st.Err,
		LastSync:      timePtr(st.LastSync),
		LastUpload:    timePtr(st.LastUpload),
		LastUploaded:  st.LastUploaded,
		TotalUploaded: st.TotalUploaded,
		StatsLinks:    st.StatsLinks,
		CrowdBuild:    st.CrowdBuild,
		StartAtLogin:  autostartEnabled(),
		UpdateStatus:  a.UpdateStatus(),
		Supports:      platformSupports(),
		Install:       currentInstall(),
		WowOverride:   a.opts.wow,
		Activity:      a.activity.Lines(),
		snapshot:      a.Snapshot(),
	})
}

func (u *UI) show(w http.ResponseWriter, r *http.Request) {
	var body struct{ Page string }
	_ = readBody(r, &body)
	writeJSON(w, map[string]bool{"ok": true})
	go u.app.ShowWindow(body.Page)
}

func (u *UI) sync(w http.ResponseWriter, r *http.Request) {
	var body struct{ What string }
	if err := readBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	kind := map[string]string{"all": "sync", "upload": "upload", "crowd": "crowd", "update": "update"}[body.What]
	if kind == "" {
		writeError(w, http.StatusBadRequest, errors.New("unknown sync"))
		return
	}
	if u.app.setup.Load() {
		writeError(w, http.StatusConflict, errors.New("install Hindsight first"))
		return
	}
	writeJSON(w, map[string]bool{"queued": u.app.request(kind)})
}

func (u *UI) preview(w http.ResponseWriter, r *http.Request) {
	var files []PreviewFile
	if err := u.app.do(func() { files = u.app.syncer.Preview() }); err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, map[string]any{"files": files, "server": u.app.syncer.client.base})
}

// lastUploadPath keeps the exact body of the last upload the server accepted.
func lastUploadPath(dir string) string { return filepath.Join(dir, "last-upload.json") }

func (u *UI) lastUpload(w http.ResponseWriter, r *http.Request) {
	data, err := os.ReadFile(lastUploadPath(u.app.dir))
	if err != nil {
		writeJSON(w, map[string]any{"none": true})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (u *UI) folders(w http.ResponseWriter, r *http.Request) {
	var body struct{ Action, Path string }
	if err := readBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	a := u.app
	if a.opts.wow != "" {
		writeError(w, http.StatusConflict, errors.New("Hindsight was started with -wow, so its folder is fixed"))
		return
	}
	var err error
	switch body.Action {
	case "add":
		root, cerr := CheckFolder(body.Path)
		if cerr != nil {
			writeError(w, http.StatusBadRequest, cerr)
			return
		}
		err = a.do(func() { a.addFolder(root) })
	case "remove":
		err = a.do(func() { a.removeFolder(body.Path) })
	case "rescan":
		err = a.do(func() { a.applyRoots() })
	case "unhide":
		err = a.do(func() { a.unhideFolders() })
	default:
		writeError(w, http.StatusBadRequest, errors.New("unknown action"))
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, a.Snapshot())
}

// browse lists the folders inside path, for picking a WoW folder by hand ("" lists the drives).
func (u *UI) browse(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	type entry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	out := struct {
		Path    string  `json:"path"`
		Parent  string  `json:"parent"`
		Dirs    []entry `json:"dirs"`
		Forever string  `json:"forever,omitempty"` // the WoW Forever folder this one is or holds
		Error   string  `json:"error,omitempty"`
	}{Path: path, Dirs: []entry{}}

	if path == "" {
		for _, root := range browseRoots() {
			out.Dirs = append(out.Dirs, entry{Name: root, Path: root})
		}
		writeJSON(w, out)
		return
	}
	path = filepath.Clean(path)
	out.Path = path
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	} // else: a drive or "/", whose parent is the list of drives ("")
	if root, ok := foreverRoot(path); ok {
		out.Forever = root
	}
	items, err := os.ReadDir(path)
	if err != nil {
		out.Error = "can't open this folder"
		writeJSON(w, out)
		return
	}
	for _, it := range items {
		if !it.IsDir() || strings.HasPrefix(it.Name(), ".") || strings.HasPrefix(it.Name(), "$") {
			continue
		}
		out.Dirs = append(out.Dirs, entry{Name: it.Name(), Path: filepath.Join(path, it.Name())})
	}
	sort.Slice(out.Dirs, func(i, j int) bool { return strings.ToLower(out.Dirs[i].Name) < strings.ToLower(out.Dirs[j].Name) })
	writeJSON(w, out)
}

func (u *UI) settings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		StartAtLogin *bool `json:"startAtLogin"`
		AutoUpdate   *bool `json:"autoUpdate"`
		Paused       *bool `json:"paused"`
		Sharing      *bool `json:"sharing"`
	}
	if err := readBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	a := u.app
	if body.StartAtLogin != nil {
		if err := setStartAtLogin(*body.StartAtLogin); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("start at sign-in: %w", err))
			return
		}
	}
	if err := a.do(func() {
		if body.AutoUpdate != nil {
			a.setAutoUpdate(*body.AutoUpdate)
		}
		if body.Paused != nil {
			a.setPaused(*body.Paused)
		}
		if body.Sharing != nil {
			a.setSharing(*body.Sharing)
		}
	}); err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------------------
// Privacy & trust: what this program does, with this computer's actual paths.

type pathNote struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

type trustInfo struct {
	Server      string     `json:"server"`
	Reads       []pathNote `json:"reads"`
	Writes      []pathNote `json:"writes"`
	Sends       []string   `json:"sends"`
	Never       []string   `json:"never"`
	ReleaseKey  string     `json:"releaseKey"` // fingerprint of the key updates must be signed with
	ExeSHA256   string     `json:"exeSha256"`  // this program's own SHA-256, to compare with the website
	Exe         string     `json:"exe"`
	SettingsDir string     `json:"settingsDir"`
	LogPath     string     `json:"logPath"`
}

var exeHash struct {
	once sync.Once
	sum  string
}

func ownSHA256() string {
	exeHash.once.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err == nil {
			exeHash.sum = hex.EncodeToString(h.Sum(nil))
		}
	})
	return exeHash.sum
}

func releaseKeyFingerprint() string {
	key, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(key)
	hexed := strings.ToUpper(hex.EncodeToString(sum[:8]))
	var parts []string
	for i := 0; i < len(hexed); i += 4 {
		parts = append(parts, hexed[i:i+4])
	}
	return strings.Join(parts, " ")
}

func (u *UI) trust(w http.ResponseWriter, r *http.Request) {
	a := u.app
	snap := a.Snapshot()
	info := trustInfo{
		Server:      a.syncer.client.base,
		ReleaseKey:  releaseKeyFingerprint(),
		ExeSHA256:   ownSHA256(),
		SettingsDir: a.dir,
		LogPath:     a.logPath,
		Sends: []string{
			"Finished quests from the Hindsight addon's outbox: quest ID and title, turned in or abandoned, how long it took, XP and money gained, kills, deaths, group size, zone, character level, class, race and faction, items dropped for its objectives, and when each objective moved.",
			"How long each character level took, and where deaths happened (zone and map position).",
			"The addon's random install ID, which Hindsight made up when you installed it. It isn't linked to your Battle.net account or your characters.",
			"The addon's key, another random value it made up and never shares in game, so only you can send records as your install (with this app, or by code from the website).",
			"Records other Hindsight players on your realm asked this computer to carry, in the same anonymous form (only with carrying switched on in the addon).",
			"Like any connection, your IP address reaches the server. The server keeps only a salted hash of it, to limit new installs per address.",
			"All of it only while \"Share my finished quests\" is on (Settings). Off, nothing is uploaded from this computer, and crowd data still comes down.",
		},
		Never: []string{
			"Character, account or Battle.net names, your chat, your friends list, or your position outside of where a death happened.",
			"Anything from other addons, or any file outside the folders listed here.",
			"Anything at all while you're not playing: it only reads the addon's file after WoW saves it.",
		},
	}
	if exe, err := os.Executable(); err == nil {
		info.Exe = exe
	}
	for _, f := range snap.Folders {
		info.Reads = append(info.Reads,
			pathNote{filepath.Join(f.Path, "WTF", "Account", "<account>", "SavedVariables", "Hindsight.lua"), "The Hindsight addon's saved data: its outbox of finished quests. Only this one file per account."},
			pathNote{filepath.Join(f.Path, "Interface", "AddOns", "Hindsight", "Hindsight.toc"), "To see that the addon is installed, and which version."},
		)
		info.Writes = append(info.Writes,
			pathNote{filepath.Join(f.Path, "Interface", "AddOns", "Hindsight", "Data", "Crowd.lua"), "The crowd data, so the addon can show what every player's quests looked like."},
			pathNote{filepath.Join(f.Path, "Interface", "AddOns", "Hindsight", "Data", "Uploader.lua"), "A note telling the addon this app runs here, and which carried records are already uploaded."},
		)
	}
	info.Reads = append(info.Reads, platformReads()...)
	info.Writes = append(info.Writes, pathNote{a.dir, "Its own settings, log, the downloaded crowd data and a copy of the last upload."})
	info.Writes = append(info.Writes, platformWrites()...)
	writeJSON(w, info)
}

func (u *UI) logText(w http.ResponseWriter, r *http.Request) {
	data, err := os.ReadFile(u.app.logPath)
	if err != nil {
		data = []byte{}
	}
	if len(data) > 256<<10 {
		data = data[len(data)-256<<10:]
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(data)
}

// open shows one of Hindsight's own files or folders, or the website, in the system's file
// browser. Only paths Hindsight uses are accepted.
func (u *UI) open(w http.ResponseWriter, r *http.Request) {
	var body struct{ What, Path string }
	if err := readBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	a := u.app
	var target string
	switch body.What {
	case "website":
		target = statusPageURL
	case "privacy":
		target = statusPageURL + "/privacy"
	case "log":
		target = a.logPath
	case "settings":
		target = a.dir
	case "program":
		if exe, err := os.Executable(); err == nil {
			target = filepath.Dir(exe)
		}
	case "stats": // only a link this app made
		for _, link := range a.syncer.Status().StatsLinks {
			if link == body.Path {
				target = link
			}
		}
	case "folder":
		for _, f := range a.Snapshot().Folders {
			if f.Path == body.Path {
				target = f.Path
			}
		}
	}
	if target == "" {
		writeError(w, http.StatusBadRequest, errors.New("nothing to open"))
		return
	}
	openWithShell(target)
	writeJSON(w, map[string]bool{"ok": true})
}
