package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testApp is a running App (loop and window server) against a fake server and a fake WoW folder.
type testApp struct {
	*App
	t   *testing.T
	srv *fakeServer
	url string // the window server
}

func newTestApp(t *testing.T, wowDir string) *testApp {
	t.Helper()
	fs := &fakeServer{etag: `"b7"`}
	server := httptest.NewServer(fs.handler())
	t.Cleanup(server.Close)

	dir := filepath.Join(t.TempDir(), "Hindsight") // named like the real settings folder
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	feed := newActivity(50)
	lf := &logFile{}
	logger := log.New(io.MultiWriter(lf, feed), "", log.LstdFlags)
	state, _ := loadState(filepath.Join(dir, "state.json"))
	client := NewClient(server.URL)
	client.Sent = func(body []byte) { saveLastUpload(dir, server.URL, body) }
	syncer := NewSyncer(client, state, dir, ResolveRoots("", state), logger)
	if wowDir != "" {
		state.Folders = []string{wowDir}
		syncer.SetRoots(ResolveRoots("", state))
	}
	mustBeTemp(t, append([]string{dir}, syncer.roots...)...)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a := &App{dir: dir, syncer: syncer, state: state, statePath: filepath.Join(dir, "state.json"), logFile: lf,
		logPath: filepath.Join(dir, "uploader.log"), log: logger, activity: feed, interval: time.Hour,
		requests: make(chan request, 8), quit: cancel, releaseLock: func() {}, window: newWindow(logger)}
	ui, err := startUI(a, instanceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ui.Close)
	a.ui = ui
	a.state.Paused = true // the tests sync when they ask to
	go a.loop(ctx)
	return &testApp{App: a, t: t, srv: fs, url: "http://127.0.0.1:" + strconv.Itoa(ui.port)}
}

// call makes a window request with the key; body nil means GET.
func (ta *testApp) call(path string, body any, out any) int {
	ta.t.Helper()
	method, reader := http.MethodGet, io.Reader(nil)
	if body != nil {
		data, _ := json.Marshal(body)
		method, reader = http.MethodPost, bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, ta.url+path, reader)
	req.Header.Set(keyHeader, ta.ui.key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		ta.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			ta.t.Fatalf("%s: %v", path, err)
		}
	}
	return resp.StatusCode
}

func (ta *testApp) waitIdle() {
	ta.t.Helper()
	if err := ta.do(func() {}); err != nil {
		ta.t.Fatal(err)
	}
}

func TestWindowServerRefusesOtherPagesAndHosts(t *testing.T) {
	ta := newTestApp(t, "")
	get := func(path, key, host string) int {
		req, _ := http.NewRequest(http.MethodGet, ta.url+path, nil)
		if key != "" {
			req.Header.Set(keyHeader, key)
		}
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := get("/api/status", "", ""); code != http.StatusForbidden {
		t.Errorf("no key: %d, want 403", code)
	}
	if code := get("/api/status", strings.Repeat("0", 64), ""); code != http.StatusForbidden {
		t.Errorf("wrong key: %d, want 403", code)
	}
	if code := get("/api/status", ta.ui.key, "evil.example:"+strconv.Itoa(ta.ui.port)); code != http.StatusForbidden {
		t.Errorf("another host (DNS rebinding): %d, want 403", code)
	}
	if code := get("/api/status", ta.ui.key, ""); code != http.StatusOK {
		t.Errorf("with the key: %d, want 200", code)
	}
	// The page itself needs no key (it holds no data), but sends no secrets either.
	req, _ := http.NewRequest(http.MethodGet, ta.url+"/", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(page, []byte("<title>Hindsight</title>")) {
		t.Errorf("page: %d %q", resp.StatusCode, page)
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Errorf("no content security policy")
	}
	if bytes.Contains(page, []byte(ta.ui.key)) {
		t.Errorf("the page contains the key")
	}
}

func TestInstanceFileLetsASecondStartReachTheFirst(t *testing.T) {
	ta := newTestApp(t, "")
	info, ok := readInstance(ta.dir)
	if !ok || info.Port != ta.ui.port || info.Key != ta.ui.key {
		t.Fatalf("instance file: %+v %v", info, ok)
	}
	// A restart reuses the port and key, so an open window keeps working.
	ta.ui.Close()
	ui2, err := startUI(ta.App, info)
	if err != nil {
		t.Fatal(err)
	}
	defer ui2.Close()
	if ui2.port != info.Port || ui2.key != info.Key {
		t.Errorf("restart got port %d key %s..., want the same", ui2.port, ui2.key[:6])
	}
}

func TestStatusShowsFoldersAndAddonVersion(t *testing.T) {
	wowDir, _, _ := fakeWoW(t)
	toc := filepath.Join(wowDir, "_forever_", "Interface", "AddOns", "Hindsight", "Hindsight.toc")
	_ = os.WriteFile(toc, []byte("## Interface: 16001\n## Version: 0.3.1\n"), 0o644)
	ta := newTestApp(t, wowDir)
	ta.waitIdle()
	var st uiStatus
	if code := ta.call("/api/status", nil, &st); code != 200 {
		t.Fatalf("status %d", code)
	}
	if len(st.Folders) != 1 || !st.Folders[0].Addon || st.Folders[0].AddonVersion != "0.3.1" || !st.Folders[0].Manual {
		t.Errorf("folders: %+v", st.Folders)
	}
	if !st.Paused || st.Version != version {
		t.Errorf("status: paused %v version %s", st.Paused, st.Version)
	}
}

func TestFoldersAddRemoveAndBringBack(t *testing.T) {
	wowDir, _, _ := fakeWoW(t)
	ta := newTestApp(t, "")
	ta.waitIdle()

	var snap snapshot
	if code := ta.call("/api/folders", map[string]string{"action": "add", "path": t.TempDir()}, nil); code != http.StatusBadRequest {
		t.Errorf("adding a folder without WoW: %d, want 400", code)
	}
	if code := ta.call("/api/folders", map[string]string{"action": "add", "path": wowDir}, &snap); code != 200 {
		t.Fatalf("add: %d", code)
	}
	root := filepath.Join(wowDir, "_forever_")
	if len(snap.Folders) != 1 || snap.Folders[0].Path != root {
		t.Fatalf("after add: %+v", snap.Folders)
	}
	if roots := ta.syncer.Status().Roots; len(roots) != 1 || roots[0] != root {
		t.Errorf("syncer watches %v", roots)
	}

	if code := ta.call("/api/folders", map[string]string{"action": "remove", "path": root}, &snap); code != 200 {
		t.Fatalf("remove: %d", code)
	}
	if len(snap.Folders) != 0 || len(snap.Hidden) != 1 {
		t.Errorf("after remove: folders %v hidden %v", snap.Folders, snap.Hidden)
	}
	// Remembered as the last WoW folder, it must not come back on its own.
	ta.call("/api/folders", map[string]string{"action": "rescan"}, &snap)
	if len(snap.Folders) != 0 {
		t.Errorf("a removed folder came back: %v", snap.Folders)
	}
	ta.call("/api/folders", map[string]string{"action": "unhide"}, &snap)
	if len(snap.Hidden) != 0 {
		t.Errorf("still hidden: %v", snap.Hidden)
	}
	saved, _ := loadState(filepath.Join(ta.dir, "state.json"))
	if len(saved.Folders) != 0 || len(saved.Ignored) != 0 {
		t.Errorf("saved state: folders %v ignored %v", saved.Folders, saved.Ignored)
	}
}

func TestPreviewShowsWhatWouldBeSentAndSendsNothing(t *testing.T) {
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1, 2, 3}, true)
	ta := newTestApp(t, wowDir)
	var out struct{ Files []PreviewFile }
	if code := ta.call("/api/preview", nil, &out); code != 200 {
		t.Fatalf("preview %d", code)
	}
	if len(out.Files) != 1 || len(out.Files[0].Own) != 3 || out.Files[0].Account != "SOMEACCOUNT" || out.Files[0].Install != "0123456789abcdef" {
		t.Fatalf("preview: %+v", out.Files)
	}
	if len(ta.srv.uploads) != 0 {
		t.Errorf("the preview uploaded something")
	}

	// After an upload: nothing waiting, and the exact body is kept for the window.
	ta.call("/api/sync", map[string]string{"what": "upload"}, nil)
	ta.waitIdle()
	ta.call("/api/preview", nil, &out)
	if len(out.Files[0].Own) != 0 {
		t.Errorf("still waiting after the upload: %d", len(out.Files[0].Own))
	}
	var last struct {
		To   string
		Body struct {
			Install string
			Records []map[string]any
		}
	}
	ta.call("/api/last-upload", nil, &last)
	if last.Body.Install != "0123456789abcdef" || len(last.Body.Records) != 3 || !strings.HasSuffix(last.To, "/api/v1/upload") {
		t.Errorf("last upload: %+v", last)
	}
}

func TestUploadOnlyAndCrowdOnly(t *testing.T) {
	wowDir, sv, crowdPath := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	ta := newTestApp(t, wowDir)

	ta.call("/api/sync", map[string]string{"what": "upload"}, nil)
	ta.waitIdle()
	if len(ta.srv.uploads) != 1 || ta.srv.crowdHit != 0 {
		t.Errorf("upload only: %d uploads, %d crowd checks", len(ta.srv.uploads), ta.srv.crowdHit)
	}

	writeSV(t, sv, []int{1, 2}, true)
	ta.call("/api/sync", map[string]string{"what": "crowd"}, nil)
	ta.waitIdle()
	if len(ta.srv.uploads) != 1 || ta.srv.crowdHit != 1 {
		t.Errorf("crowd only: %d uploads, %d crowd checks", len(ta.srv.uploads), ta.srv.crowdHit)
	}
	if got, _ := os.ReadFile(crowdPath); string(got) != crowdBody {
		t.Errorf("crowd data not installed: %q", got)
	}
	// "Download crowd data" gets it in full even when we already have that build.
	ta.call("/api/sync", map[string]string{"what": "crowd"}, nil)
	ta.waitIdle()
	if ta.srv.crowdHit != 2 || ta.state.CrowdETag != `"b7"` {
		t.Errorf("second crowd download: %d hits, etag %s", ta.srv.crowdHit, ta.state.CrowdETag)
	}
}

func TestSettingsPauseAndAutoUpdate(t *testing.T) {
	ta := newTestApp(t, "")
	f := false
	if code := ta.call("/api/settings", map[string]*bool{"paused": &f, "autoUpdate": &f}, nil); code != 200 {
		t.Fatalf("settings %d", code)
	}
	saved, _ := loadState(filepath.Join(ta.dir, "state.json"))
	if saved.Paused || !saved.NoAutoUpdate {
		t.Errorf("saved: paused %v noAutoUpdate %v", saved.Paused, saved.NoAutoUpdate)
	}
	if snap := ta.Snapshot(); snap.Paused || snap.AutoUpdate {
		t.Errorf("snapshot: %+v", snap)
	}
}

func TestBrowseListsFoldersAndSpotsWoW(t *testing.T) {
	wowDir, _, _ := fakeWoW(t)
	ta := newTestApp(t, "")
	var out struct {
		Path, Parent, Forever string
		Dirs                  []struct{ Name, Path string }
	}
	ta.call("/api/browse?path="+url.QueryEscape(wowDir), nil, &out)
	if out.Forever != filepath.Join(wowDir, "_forever_") {
		t.Errorf("forever: %q", out.Forever)
	}
	if len(out.Dirs) != 1 || out.Dirs[0].Name != "_forever_" || out.Parent != filepath.Dir(wowDir) {
		t.Errorf("browse: %+v", out)
	}
}

func TestTrustListsTheRealPaths(t *testing.T) {
	wowDir, _, _ := fakeWoW(t)
	ta := newTestApp(t, wowDir)
	ta.waitIdle()
	var info trustInfo
	ta.call("/api/trust", nil, &info)
	joined := func(list []pathNote) string {
		var b strings.Builder
		for _, p := range list {
			b.WriteString(p.Path + "\n")
		}
		return b.String()
	}
	if !strings.Contains(joined(info.Reads), filepath.Join("SavedVariables", "Hindsight.lua")) {
		t.Errorf("reads: %v", info.Reads)
	}
	if !strings.Contains(joined(info.Writes), filepath.Join("Data", "Crowd.lua")) || !strings.Contains(joined(info.Writes), ta.dir) {
		t.Errorf("writes: %v", info.Writes)
	}
	if len(info.ExeSHA256) != 64 || len(info.ReleaseKey) != 19 || info.Server == "" || len(info.Sends) == 0 || len(info.Never) == 0 {
		t.Errorf("trust: %+v", info)
	}
}

func TestUninstallPlanAndRemoval(t *testing.T) {
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	forever := filepath.Join(wowDir, "_forever_")
	charSV := filepath.Join(forever, "WTF", "Account", "SOMEACCOUNT", "Realm", "Char", "SavedVariables", "Hindsight.lua")
	_ = os.MkdirAll(filepath.Dir(charSV), 0o755)
	_ = os.WriteFile(charSV, []byte("HindsightCharDB = {}\n"), 0o644)
	_ = os.WriteFile(sv+".bak", []byte("old\n"), 0o644)
	ta := newTestApp(t, wowDir)
	ta.call("/api/sync", map[string]string{"what": "all"}, nil) // writes the marker
	ta.waitIdle()
	addon := filepath.Join(forever, "Interface", "AddOns", "Hindsight")
	marker := filepath.Join(addon, "Data", "Uploader.lua")
	if !exists(marker) {
		t.Fatal("no marker after a sync")
	}

	paths := func(addonToo, dataToo bool) []string {
		var plan struct{ Items []removal }
		q := "/api/uninstall?addon=" + map[bool]string{true: "1", false: "0"}[addonToo] + "&data=" + map[bool]string{true: "1", false: "0"}[dataToo]
		ta.call(q, nil, &plan)
		var out []string
		for _, it := range plan.Items {
			out = append(out, it.Path)
		}
		return out
	}
	plain := paths(false, false)
	released := "Install 0123456789abcdef on " + ta.syncer.client.base
	if !slices.Contains(plain, released) {
		t.Errorf("the plan doesn't give the install's claim back: %v", plain)
	}
	if _, ok := ta.srv.claimed["0123456789abcdef"]; !ok {
		t.Fatal("the sync didn't claim the install")
	}
	if !slices.Contains(plain, marker) || !slices.Contains(plain, ta.dir) || slices.Contains(plain, addon) || slices.Contains(plain, sv) {
		t.Errorf("plain plan: %v", plain)
	}
	full := paths(true, true)
	for _, want := range []string{addon, sv, sv + ".bak", charSV, ta.dir} {
		if !slices.Contains(full, want) {
			t.Errorf("full plan misses %s: %v", want, full)
		}
	}
	if slices.Contains(full, marker) {
		t.Errorf("full plan removes the marker separately from the addon it's in")
	}

	// Removing for real (the program itself is only listed: it goes after exiting).
	for _, f := range ta.Snapshot().Folders {
		mustBeTemp(t, f.Path)
	}
	var results []removalResult
	if err := ta.do(func() { results = ta.uninstall(false, true) }); err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Error != "" {
			t.Errorf("%s: %s", r.Path, r.Error)
		}
	}
	if _, ok := ta.srv.claimed["0123456789abcdef"]; ok {
		t.Errorf("the install is still claimed on the server: a reinstall couldn't upload")
	}
	if exists(marker) || exists(ta.dir) || exists(sv) || exists(charSV) {
		t.Errorf("left behind: marker %v settings %v saved data %v %v", exists(marker), exists(ta.dir), exists(sv), exists(charSV))
	}
	if !exists(filepath.Join(addon, "Hindsight.toc")) {
		t.Errorf("the addon was removed without being asked")
	}
	if len(ta.cleanupLater) == 0 || !exists(ta.cleanupLater[len(ta.cleanupLater)-1]) {
		t.Errorf("the program should be left for after exiting: %v", ta.cleanupLater)
	}
	// Nothing writes anymore: a sync asked for now does nothing.
	before := len(ta.srv.uploads)
	writeSV(t, filepath.Join(forever, "WTF", "Account", "SOMEACCOUNT", "SavedVariables", "Hindsight.lua"), []int{5}, true)
	ta.request("sync")
	ta.waitIdle()
	if len(ta.srv.uploads) != before || exists(marker) {
		t.Errorf("synced after uninstalling")
	}
}

func TestActivityKeepsTheLastLines(t *testing.T) {
	a := newActivity(3)
	_, _ = a.Write([]byte("one\ntwo\nthr"))
	_, _ = a.Write([]byte("ee\nfour\nfive\n"))
	if got := a.Lines(); !slices.Equal(got, []string{"three", "four", "five"}) {
		t.Errorf("lines: %v", got)
	}
}

func TestResolveRootsHonorsThePlayersChoices(t *testing.T) {
	a, _, _ := fakeWoW(t)
	b, _, _ := fakeWoW(t)
	ra, rb := filepath.Join(a, "_forever_"), filepath.Join(b, "_forever_")
	st := &State{WoWPath: a, Folders: []string{b}}
	if got := ResolveRoots("", st); len(got) != 2 || got[0] != rb || got[1] != ra {
		t.Errorf("added first, then remembered: %v", got)
	}
	st.Ignored = []string{ra}
	if got := ResolveRoots("", st); len(got) != 1 || got[0] != rb {
		t.Errorf("ignored skipped: %v", got)
	}
	st.Ignored = []string{rb} // added and ignored: added wins
	if got := ResolveRoots("", st); len(got) != 2 {
		t.Errorf("added beats ignored: %v", got)
	}
	if _, err := CheckFolder(t.TempDir()); err == nil {
		t.Errorf("a folder without WoW passed")
	}
}

func TestProblemsAreExplainedInPlainWords(t *testing.T) {
	for raw, want := range map[string]string{
		`Get "https://x/api/v1/crowd.lua": tls: failed to verify certificate: x509: certificate signed by unknown authority`:                    "certificate isn't valid",
		`dial tcp: lookup hindsight.example: no such host`:                                                                                      "Is this computer online?",
		`dial tcp 1.2.3.4:443: connectex: No connection could be made`:                                                                          "Can't reach",
		`server refused this install: this install is registered to another uploader`:                                                           "another copy of this app",
		`server refused this install: this install sends its records from the website: update the Hindsight app so it can show the addon's key`: "only by code from the website",
		`something nobody expected`: "something nobody expected",
	} {
		if got := friendlyError(raw); !strings.Contains(got, want) {
			t.Errorf("%q -> %q, want it to say %q", raw, got, want)
		}
	}
}

func TestReleaseTellsAnOldServerApart(t *testing.T) {
	old := httptest.NewServer(http.NotFoundHandler()) // knows no release request
	defer old.Close()
	if err := NewClient(old.URL).Release(context.Background(), "0123456789abcdef", strings.Repeat("ab", 32)); err == nil {
		t.Error("a server without the release request counted as released")
	}
	fs := &fakeServer{}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	if err := NewClient(srv.URL).Release(context.Background(), "0123456789abcdef", strings.Repeat("ab", 32)); err != nil {
		t.Errorf("an install the server never saw: %v", err)
	}
}

func TestSharingOffUploadsNothing(t *testing.T) {
	wowDir, sv, crowdPath := fakeWoW(t)
	writeSV(t, sv, []int{1, 2}, true)
	ta := newTestApp(t, wowDir)
	marker := filepath.Join(filepath.Dir(crowdPath), "Uploader.lua")
	ta.call("/api/sync", map[string]string{"what": "all"}, nil)
	ta.waitIdle()
	if len(ta.srv.uploads) != 1 || !exists(marker) {
		t.Fatalf("sharing on: %d uploads, marker %v", len(ta.srv.uploads), exists(marker))
	}

	off := false
	ta.call("/api/settings", map[string]*bool{"sharing": &off}, nil)
	ta.waitIdle()
	writeSV(t, sv, []int{1, 2, 3}, true)
	ta.call("/api/sync", map[string]string{"what": "all"}, nil)
	ta.waitIdle()
	if len(ta.srv.uploads) != 1 {
		t.Errorf("uploaded with sharing off")
	}
	if exists(marker) {
		t.Errorf("the note telling the addon this app uploads is still there")
	}
	if got, _ := os.ReadFile(crowdPath); string(got) != crowdBody {
		t.Errorf("crowd data stopped coming down")
	}
	if ta.Snapshot().Sharing {
		t.Errorf("snapshot says sharing is on")
	}
	saved, _ := loadState(filepath.Join(ta.dir, "state.json"))
	if !saved.NoSharing {
		t.Errorf("not saved")
	}

	on := true
	ta.call("/api/settings", map[string]*bool{"sharing": &on}, nil)
	ta.waitIdle()
	ta.waitIdle() // switching on asks for a sync
	if len(ta.srv.uploads) != 2 || !exists(marker) {
		t.Errorf("sharing on again: %d uploads, marker %v", len(ta.srv.uploads), exists(marker))
	}
}
