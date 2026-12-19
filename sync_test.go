package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const crowdBody = "-- Crowd data: test\nlocal _, ns = ...\nns.Crowd = { schema = 1, generated = 1, quests = {}, levels = {} }\n"

type fakeServer struct {
	mu       sync.Mutex
	uploads  []map[string]any
	tokens   []string // the X-Hindsight-Token of each upload
	keys     []string // the X-Hindsight-Key of each upload ("" when none)
	gens     []string // the X-Hindsight-Stats-Gen of each upload ("" when none)
	crowdHit int
	etag     string
	claimed  map[string]string // install -> token, like the real server
}

func (f *fakeServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/upload", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		token := r.Header.Get("X-Hindsight-Token")
		install, _ := body["install"].(string)
		if f.claimed == nil {
			f.claimed = map[string]string{}
		}
		issued := ""
		if have, ok := f.claimed[install]; ok {
			if token != have {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"error":"this install is registered to another uploader"}`)
				return
			}
		} else if token == "new" {
			issued = strings.Repeat("ab", 32)
			f.claimed[install] = issued
		}
		f.uploads = append(f.uploads, body)
		f.tokens = append(f.tokens, token)
		f.keys = append(f.keys, r.Header.Get("X-Hindsight-Key"))
		f.gens = append(f.gens, r.Header.Get("X-Hindsight-Stats-Gen"))
		n := len(body["records"].([]any))
		if groups, ok := body["relayed"].([]any); ok {
			for _, g := range groups {
				n += len(g.(map[string]any)["records"].([]any))
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": n, "token": issued})
	})
	mux.HandleFunc("POST /api/v1/installs/release", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Install string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		have, ok := f.claimed[body.Install]
		switch {
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"no such install"}`)
		case have != r.Header.Get("X-Hindsight-Token"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"this install is registered to another uploader"}`)
		default:
			delete(f.claimed, body.Install)
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	})
	mux.HandleFunc("GET /api/v1/crowd.lua", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.crowdHit++
		f.mu.Unlock()
		if r.Header.Get("If-None-Match") == f.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", f.etag)
		w.Header().Set("X-Hindsight-Build", "7")
		_, _ = io.WriteString(w, crowdBody)
	})
	return mux
}

// A fake WoW install: <tmp>/World of Warcraft/_forever_ with one account and the addon installed.
func fakeWoW(t *testing.T) (wowDir, svPath, crowdPath string) {
	t.Helper()
	wowDir = filepath.Join(t.TempDir(), "World of Warcraft")
	forever := filepath.Join(wowDir, "_forever_")
	svPath = filepath.Join(forever, "WTF", "Account", "SOMEACCOUNT", "SavedVariables", "Hindsight.lua")
	addon := filepath.Join(forever, "Interface", "AddOns", "Hindsight")
	for _, d := range []string{filepath.Dir(svPath), filepath.Join(addon, "Data")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(addon, "Hindsight.toc"), []byte("## Interface: 16001\n"), 0o644)
	crowdPath = filepath.Join(addon, "Data", "Crowd.lua")
	_ = os.WriteFile(crowdPath, []byte("-- empty default\n"), 0o644)
	return
}

func writeSV(t *testing.T, path string, ids []int, contribute bool) {
	t.Helper()
	writeSVAs(t, path, "0123456789abcdef", ids, contribute)
}

// writeSVAs is writeSV for another install.
func writeSVAs(t *testing.T, path, install string, ids []int, contribute bool) {
	t.Helper()
	var b strings.Builder
	b.WriteString("HindsightDB = {\r\n[\"installId\"] = \"" + install + "\",\r\n")
	b.WriteString("[\"sendKey\"] = \"" + testAddonKey + "\",\r\n")
	b.WriteString("[\"settings\"] = {\r\n[\"contribute\"] = " + map[bool]string{true: "true", false: "false"}[contribute] + ",\r\n},\r\n")
	b.WriteString("[\"outbox\"] = {\r\n")
	for _, id := range ids {
		b.WriteString("{\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 100,\r\n[\"av\"] = \"0.1.0\",\r\n[\"id\"] = " + strconv.Itoa(id) + ",\r\n},\r\n")
	}
	b.WriteString("},\r\n}\r\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute) // settled: WoW finished writing it
	_ = os.Chtimes(path, old, old)
}

func newTestSyncer(t *testing.T, server, wowDir string) (*Syncer, string) {
	t.Helper()
	dir := t.TempDir()
	state, _ := loadState(filepath.Join(dir, "state.json"))
	roots := FindForeverRoots(wowDir, "")
	if len(roots) != 1 {
		t.Fatalf("found roots %v", roots)
	}
	mustBeTemp(t, roots...)
	return NewSyncer(NewClient(server), state, dir, roots, log.New(io.Discard, "", 0)), dir
}

func TestUploadsOnlyNewRecordsAndInstallsCrowd(t *testing.T) {
	fs := &fakeServer{etag: `"v7"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, crowdPath := fakeWoW(t)
	writeSV(t, sv, []int{1, 2, 3}, true)
	s, dir := newTestSyncer(t, srv.URL, wowDir)
	ctx := context.Background()

	if err := s.RunOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 1 || len(fs.uploads[0]["records"].([]any)) != 3 || fs.uploads[0]["install"] != "0123456789abcdef" {
		t.Fatalf("uploads = %v", fs.uploads)
	}
	if got, _ := os.ReadFile(crowdPath); string(got) != crowdBody {
		t.Fatalf("crowd data not installed: %q", got)
	}
	if st := s.Status(); st.CrowdBuild != 7 || st.TotalUploaded != 3 {
		t.Fatalf("status = %+v", st)
	}

	// Unchanged file: nothing read or sent.
	if err := s.RunOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 1 {
		t.Fatalf("re-uploaded an unchanged file")
	}

	// WoW rewrites the file with two more records (and the addon trimmed the oldest).
	writeSV(t, sv, []int{2, 3, 4, 5}, true)
	if err := s.RunOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 2 {
		t.Fatalf("expected a second upload")
	}
	recs := fs.uploads[1]["records"].([]any)
	if len(recs) != 2 || recs[0].(map[string]any)["id"] != 4.0 {
		t.Fatalf("second upload = %v", recs)
	}

	// An addon update put the empty default back: the uploader repairs it from its cache.
	_ = os.WriteFile(crowdPath, []byte("-- empty default\n"), 0o644)
	if err := s.RunOnce(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(crowdPath); string(got) != crowdBody {
		t.Fatalf("crowd data not repaired")
	}

	// A restart remembers what was uploaded.
	state, _ := loadState(filepath.Join(dir, "state.json"))
	if state.Uploaded["0123456789abcdef"] != 5 || state.CrowdETag != `"v7"` {
		t.Fatalf("saved state = %+v", state)
	}
}

func TestRespectsSharingSwitchedOff(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1, 2}, false)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 0 {
		t.Fatalf("uploaded with sharing off: %v", fs.uploads)
	}
}

func TestWaitsForWoWToFinishWriting(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	now := time.Now()
	_ = os.Chtimes(sv, now, now) // just written
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	_ = s.RunOnce(context.Background(), false)
	if len(fs.uploads) != 0 {
		t.Fatalf("read a file WoW may still be writing")
	}
}

func TestServerDownIsAnErrorAndNothingIsLost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1, 2}, true)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err == nil {
		t.Fatal("expected an error with the server down")
	}
	if s.state.Uploaded["0123456789abcdef"] != 0 {
		t.Fatal("marked records uploaded that weren't")
	}
}

func TestFindsForeverFromDifferentStartingPoints(t *testing.T) {
	wowDir, _, _ := fakeWoW(t)
	forever := filepath.Join(wowDir, "_forever_")
	_ = os.MkdirAll(filepath.Join(wowDir, "_retail_"), 0o755)
	for _, start := range []string{wowDir, forever, filepath.Join(wowDir, "_retail_"), `"` + wowDir + `"`} {
		if root, ok := foreverRoot(start); !ok || root != forever {
			t.Errorf("from %q got %q", start, root)
		}
	}
	if _, ok := foreverRoot(t.TempDir()); ok {
		t.Error("found Forever in an empty folder")
	}
}

func TestProductDBPaths(t *testing.T) {
	db := filepath.Join(t.TempDir(), "product.db")
	_ = os.WriteFile(db, []byte("\x0a\x12wow\x12\x1eE:/Blizzard/World of Warcraft\x1a\x05enUS\x00C:/Program Files (x86)/World of Warcraft"), 0o644)
	got := pathsInProductDB(db)
	if len(got) != 2 || !strings.Contains(got[0], "Blizzard") {
		t.Fatalf("paths = %v", got)
	}
}

func TestTrayIconIsAnIco(t *testing.T) {
	ico := trayIcon()
	if len(ico) < 100 || ico[2] != 1 || string(ico[22:26]) != "\x89PNG" {
		t.Fatalf("bad icon header % x", ico[:8])
	}
}

// A saved-variables file with this account's outbox and records carried for two other players.
func writeSVWithRelay(t *testing.T, path string, contribute bool) {
	t.Helper()
	src := "HindsightDB = {\r\n[\"installId\"] = \"0123456789abcdef\",\r\n" +
		"[\"settings\"] = {\r\n[\"contribute\"] = " + map[bool]string{true: "true", false: "false"}[contribute] + ",\r\n},\r\n" +
		"[\"outbox\"] = {\r\n{\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 100,\r\n[\"id\"] = 1,\r\n},\r\n},\r\n" +
		"[\"relay\"] = {\r\n" +
		"{\r\n[\"inst\"] = \"aaaaaaaaaaaaaaaa\",\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 500,\r\n[\"id\"] = 3,\r\n}, -- [1]\r\n" +
		"{\r\n[\"inst\"] = \"aaaaaaaaaaaaaaaa\",\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 501,\r\n[\"id\"] = 4,\r\n}, -- [2]\r\n" +
		"{\r\n[\"inst\"] = \"bbbbbbbbbbbbbbbb\",\r\n[\"t\"] = \"lvl\",\r\n[\"lvl\"] = 12,\r\n[\"secs\"] = 1800,\r\n[\"id\"] = 9,\r\n}, -- [3]\r\n" +
		"{\r\n[\"inst\"] = \"0123456789abcdef\",\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 1,\r\n[\"id\"] = 50,\r\n}, -- [4] our own: never carried\r\n" +
		"{\r\n[\"inst\"] = \"not-an-install\",\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 1,\r\n[\"id\"] = 1,\r\n}, -- [5] junk\r\n" +
		"},\r\n}\r\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(path, old, old)
}

func TestCarriesOtherPlayersRecordsAndWritesTheMarker(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSVWithRelay(t, sv, true)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 2 {
		t.Fatalf("expected own upload + carried upload, got %d", len(fs.uploads))
	}
	carried := fs.uploads[1]
	if carried["install"] != "0123456789abcdef" || len(carried["records"].([]any)) != 0 {
		t.Fatalf("carried upload is sent by this install with no own records: %v", carried)
	}
	groups := carried["relayed"].([]any)
	if len(groups) != 2 {
		t.Fatalf("two other players' groups expected, got %v", groups)
	}
	a := groups[0].(map[string]any)
	recs := a["records"].([]any)
	if a["install"] != "aaaaaaaaaaaaaaaa" || len(recs) != 2 {
		t.Fatalf("group a = %v", a)
	}
	if _, has := recs[0].(map[string]any)["inst"]; has {
		t.Fatal("the internal inst field must not be uploaded")
	}
	if s.state.Uploaded["aaaaaaaaaaaaaaaa"] != 4 || s.state.Uploaded["bbbbbbbbbbbbbbbb"] != 9 {
		t.Fatalf("uploaded through = %v", s.state.Uploaded)
	}

	marker, err := os.ReadFile(filepath.Join(wowDir, "_forever_", "Interface", "AddOns", "Hindsight", "Data", "Uploader.lua"))
	if err != nil {
		t.Fatal(err)
	}
	m := string(marker)
	for _, want := range []string{"ns.Uploader = {", `["aaaaaaaaaaaaaaaa"] = 4,`, `["bbbbbbbbbbbbbbbb"] = 9,`, "synced = "} {
		if !strings.Contains(m, want) {
			t.Fatalf("marker lacks %q:\n%s", want, m)
		}
	}
	// relayDone lists only other players' installs; the account's own is in sent.
	relayDone, sent, _ := strings.Cut(m, "  sent = {")
	if strings.Contains(relayDone, "0123456789abcdef") || strings.Contains(m, "not-an-install") {
		t.Fatalf("relayDone lists only other players' installs:\n%s", m)
	}
	if !strings.Contains(sent, `["0123456789abcdef"] =`) || strings.Contains(sent, "aaaaaaaaaaaaaaaa") {
		t.Fatalf("sent lists the account's own install only:\n%s", m)
	}
	// Nothing new: nothing re-sent.
	writeSVWithRelay(t, sv, true)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 2 {
		t.Fatalf("carried records were uploaded twice")
	}
}

func TestCarriesEvenWithOwnSharingOff(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSVWithRelay(t, sv, false)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 1 || fs.uploads[0]["relayed"] == nil || len(fs.uploads[0]["records"].([]any)) != 0 {
		t.Fatalf("own records stay home, carried ones still go: %v", fs.uploads)
	}
}

func TestMarkerWrittenOnAFreshInstall(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, _, _ := fakeWoW(t) // no saved variables yet
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(wowDir, "_forever_", "Interface", "AddOns", "Hindsight", "Data", "Uploader.lua"))
	if err != nil || !strings.Contains(string(marker), "relayDone = {\n  },") {
		t.Fatalf("marker on a fresh install: %v\n%s", err, marker)
	}
}

func TestClaimsTheInstallAndKeepsItsToken(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	s, dir := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if fs.tokens[0] != "new" {
		t.Fatalf("first upload should ask for a token, sent %q", fs.tokens[0])
	}
	state, _ := loadState(filepath.Join(dir, "state.json"))
	if state.Tokens["0123456789abcdef"] != strings.Repeat("ab", 32) {
		t.Fatalf("token not saved: %v", state.Tokens)
	}
	writeSV(t, sv, []int{1, 2}, true)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if fs.tokens[1] != strings.Repeat("ab", 32) {
		t.Fatalf("later uploads must carry the token, sent %q", fs.tokens[1])
	}
}

const testAddonKey = "00112233445566778899aabbccddeeff"

// The addon's key goes with every upload, so the player can also send by code from the website.
// An addon older than 0.5 has none (and a malformed one is never sent).
func TestShowsTheAddonsKey(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(fs.keys) != 1 || fs.keys[0] != testAddonKey {
		t.Fatalf("the upload should carry the addon's key, sent %q", fs.keys)
	}
	for i, key := range []string{"", "not-a-key", strings.Repeat("A", 32)} {
		src := "HindsightDB = {\r\n[\"installId\"] = \"fedcba987654321" + strconv.Itoa(i) + "\",\r\n"
		if key != "" {
			src += "[\"sendKey\"] = \"" + key + "\",\r\n"
		}
		src += "[\"outbox\"] = {\r\n{\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 100,\r\n[\"id\"] = 1,\r\n},\r\n},\r\n}\r\n"
		if err := os.WriteFile(sv, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Duration(i+2) * time.Minute)
		_ = os.Chtimes(sv, old, old)
		if err := s.RunOnce(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if got := fs.keys[len(fs.keys)-1]; got != "" {
			t.Fatalf("key %q: nothing should be sent, sent %q", key, got)
		}
	}
}

func TestRefusedInstallIsNotRetriedUntilTheFileChanges(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`, claimed: map[string]string{"0123456789abcdef": "someone-else"}}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	err := s.RunOnce(context.Background(), false)
	var f *ForbiddenError
	if !errors.As(err, &f) || !strings.Contains(err.Error(), "another uploader") {
		t.Fatalf("expected the refusal, got %v", err)
	}
	_ = s.RunOnce(context.Background(), false)
	if len(fs.uploads) != 0 || len(fs.tokens) != 0 {
		t.Fatal("nothing should be stored for a refused install")
	}
	if s.state.Uploaded["0123456789abcdef"] != 0 {
		t.Fatal("refused records must not count as uploaded")
	}
}

// failing answers uploads with status and body in place of the fake server behind it (0: the fake
// server answers; -1: the connection drops, like a network failure).
type failing struct {
	mu     sync.Mutex
	status int
	body   string
	next   http.Handler
}

func (f *failing) set(status int, body string) {
	f.mu.Lock()
	f.status, f.body = status, body
	f.mu.Unlock()
}

func (f *failing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	status, body := f.status, f.body
	f.mu.Unlock()
	switch {
	case status == 0 || r.URL.Path != "/api/v1/upload":
		f.next.ServeHTTP(w, r)
	case status < 0:
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	default:
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func markerIn(wowDir string) string {
	return filepath.Join(wowDir, "_forever_", "Interface", "AddOns", "Hindsight", "Data", "Uploader.lua")
}

// The marker tells the addon that this app sends its records, so it stops asking the player to. When
// the server refuses the install (403), that isn't true: the marker goes (the addon asks again from
// its next load) and comes back once the server takes the records. Any other failure leaves it.
func TestMarkerOnlyWhileTheServerTakesTheInstall(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int // -1: the connection drops
		body   string
		marker bool // the addon keeps its marker
	}{
		{"registered to another uploader", 403, `{"error":"this install is registered to another uploader"}`, false},
		{"records come from the website", 403, `{"error":"this install sends its records from the website: update the Hindsight app so it can show the addon's key"}`, false},
		{"blocked", 403, `{"error":"this install is blocked"}`, false},
		{"records rejected", 400, `{"error":"bad records"}`, true},
		{"rate limited", 429, `{"error":"too many uploads, try again later"}`, true},
		{"server error", 500, "", true},
		{"bad gateway", 502, "", true},
		{"unavailable", 503, "", true},
		{"network error", -1, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := &fakeServer{etag: `"v1"`}
			up := &failing{next: fs.handler()}
			srv := httptest.NewServer(up)
			defer srv.Close()
			wowDir, sv, _ := fakeWoW(t)
			marker := markerIn(wowDir)
			writeSV(t, sv, []int{1}, true)
			s, _ := newTestSyncer(t, srv.URL, wowDir)
			ctx := context.Background()
			if err := s.RunOnce(ctx, false); err != nil {
				t.Fatal(err)
			}
			// Older addons read the marker too: what they read stays exactly as it was (sent, 0.7.1, is new).
			got, err := os.ReadFile(marker)
			want := "-- Written by the Hindsight uploader app each time it syncs. Do not edit.\nlocal _, ns = ...\n\n" +
				"ns.Uploader = {\n  version = \"" + version + "\",\n  synced = N,\n  relayDone = {\n  },\n" +
				"  sent = {\n    [\"0123456789abcdef\"] = 1,\n  },\n}\n"
			if err != nil || regexp.MustCompile(`synced = \d+,`).ReplaceAllString(string(got), "synced = N,") != want {
				t.Fatalf("marker after a good sync (%v):\n%s", err, got)
			}

			up.set(tc.status, tc.body)
			writeSV(t, sv, []int{1, 2}, true)
			if err := s.RunOnce(ctx, false); err == nil {
				t.Fatal("expected the upload to fail")
			}
			_ = s.RunOnce(ctx, false) // a later pass, the file unchanged
			if _, err := os.Stat(marker); (err == nil) != tc.marker {
				t.Fatalf("marker there: %v, want %v", err == nil, tc.marker)
			}
			if got := s.state.Uploaded["0123456789abcdef"]; got != 1 {
				t.Fatalf("uploaded through %d, want 1", got)
			}
			if tc.marker {
				// Kept, and it still says only record 1 is on the server: the addon keeps offering 2.
				if got, _ := os.ReadFile(marker); !strings.Contains(string(got), "sent = {\n    [\"0123456789abcdef\"] = 1,\n  },") {
					t.Fatalf("marker's sent after a failed upload:\n%s", got)
				}
				return
			}
			// The window keeps saying why, though the install isn't asked again until the file changes...
			if st := s.Status(); !strings.Contains(st.Err, "server refused this install") {
				t.Fatalf("status error = %q", st.Err)
			}
			// ...unless sharing is switched off in the app: then it doesn't matter.
			s.state.NoSharing = true
			_ = s.RunOnce(ctx, false)
			if st := s.Status(); st.Err != "" {
				t.Fatalf("status error with sharing off = %q", st.Err)
			}
			s.state.NoSharing = false

			// The server takes the records again (an admin reset it, or it let this app reclaim it).
			up.set(0, "")
			writeSV(t, sv, []int{1, 2, 3}, true)
			if err := s.RunOnce(ctx, false); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("marker not back: %v", err)
			}
			if st := s.Status(); st.Err != "" || s.state.Uploaded["0123456789abcdef"] != 3 {
				t.Fatalf("status error = %q, uploaded through %d", st.Err, s.state.Uploaded["0123456789abcdef"])
			}
		})
	}
}

// The marker is one file per WoW folder, shared by its accounts: a refused install takes it from its
// own folder (its other accounts' records still go up, the addon just asks for them too), not others.
func TestRefusalTakesTheMarkerFromItsFolderOnly(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`, claimed: map[string]string{"bbbbbbbbbbbbbbbb": "someone-else"}}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowA, svA, _ := fakeWoW(t)
	wowB, svB, _ := fakeWoW(t)
	otherAccount := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(svA))), "OTHERACCOUNT", "SavedVariables", "Hindsight.lua")
	if err := os.MkdirAll(filepath.Dir(otherAccount), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSVAs(t, svA, "aaaaaaaaaaaaaaaa", []int{1}, true)
	writeSVAs(t, otherAccount, "bbbbbbbbbbbbbbbb", []int{1}, true)
	writeSVAs(t, svB, "cccccccccccccccc", []int{1}, true)
	roots := append(FindForeverRoots(wowA, ""), FindForeverRoots(wowB, "")...)
	if len(roots) != 2 {
		t.Fatalf("roots = %v", roots)
	}
	mustBeTemp(t, roots...)
	dir := t.TempDir()
	state, _ := loadState(filepath.Join(dir, "state.json"))
	s := NewSyncer(NewClient(srv.URL), state, dir, roots, log.New(io.Discard, "", 0))

	var f *ForbiddenError
	if err := s.RunOnce(context.Background(), false); !errors.As(err, &f) {
		t.Fatalf("expected the refusal, got %v", err)
	}
	if len(fs.uploads) != 2 || s.state.Uploaded["aaaaaaaaaaaaaaaa"] != 1 || s.state.Uploaded["cccccccccccccccc"] != 1 {
		t.Fatalf("the other installs' records still go up: %d uploads, %v", len(fs.uploads), s.state.Uploaded)
	}
	if _, err := os.Stat(markerIn(wowA)); err == nil {
		t.Fatal("the folder with the refused install kept its marker")
	}
	if _, err := os.Stat(markerIn(wowB)); err != nil {
		t.Fatalf("the other folder lost its marker: %v", err)
	}
}

// One odd number in the saved data (an addon stored math.huge or 0/0) doesn't stop the uploads: the
// file still reads, the odd field is left out, and the rest goes up as before.
func TestOddNumbersDontStopUploads(t *testing.T) {
	for _, tok := range []string{"inf", "-inf", "nan", "-nan(ind)", "1.#INF", "-1.#IND", "1.#QNAN"} {
		t.Run(tok, func(t *testing.T) {
			fs := &fakeServer{etag: `"v1"`}
			srv := httptest.NewServer(fs.handler())
			defer srv.Close()
			wowDir, sv, _ := fakeWoW(t)
			src := "HindsightDB = {\r\n[\"installId\"] = \"0123456789abcdef\",\r\n[\"sendKey\"] = \"" + testAddonKey + "\",\r\n" +
				"[\"settings\"] = {\r\n[\"contribute\"] = true,\r\n[\"hudScale\"] = " + tok + ",\r\n},\r\n" +
				"[\"outbox\"] = {\r\n{\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 100,\r\n[\"rate\"] = " + tok + ",\r\n[\"av\"] = \"0.6.1\",\r\n[\"id\"] = 1,\r\n}, -- [1]\r\n},\r\n" +
				"[\"relay\"] = {\r\n{\r\n[\"inst\"] = \"aaaaaaaaaaaaaaaa\",\r\n[\"t\"] = \"q\",\r\n[\"q\"] = 500,\r\n[\"xp\"] = " + tok + ",\r\n[\"id\"] = 3,\r\n}, -- [1]\r\n},\r\n" +
				"}\r\nOtherAddonDB = {\r\n[\"x\"] = " + tok + ",\r\n}\r\n"
			if err := os.WriteFile(sv, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-time.Minute)
			_ = os.Chtimes(sv, old, old)
			s, _ := newTestSyncer(t, srv.URL, wowDir)
			if err := s.RunOnce(context.Background(), false); err != nil {
				t.Fatal(err)
			}
			if len(fs.uploads) != 2 || fs.keys[0] != testAddonKey || fs.uploads[0]["addon"] != "0.6.1" {
				t.Fatalf("uploads = %v, keys %q", fs.uploads, fs.keys)
			}
			own := fs.uploads[0]["records"].([]any)
			if rec := own[0].(map[string]any); len(own) != 1 || rec["q"] != 100.0 || rec["id"] != 1.0 || rec["rate"] != nil {
				t.Fatalf("own records = %v", own)
			}
			group := fs.uploads[1]["relayed"].([]any)[0].(map[string]any)
			if rec := group["records"].([]any)[0].(map[string]any); group["install"] != "aaaaaaaaaaaaaaaa" || rec["q"] != 500.0 || rec["xp"] != nil {
				t.Fatalf("carried = %v", group)
			}
			if s.state.Uploaded["0123456789abcdef"] != 1 || s.state.Uploaded["aaaaaaaaaaaaaaaa"] != 3 {
				t.Fatalf("uploaded through %v", s.state.Uploaded)
			}
		})
	}
}

// The private stats link: the same as the addon's (/hs stats) and the server's for the same key.
func TestStatsLink(t *testing.T) {
	got := StatsLink("https://hindsight.fragfestgaming.com/", "0123456789abcdef0123456789abcdef", 0)
	if want := "https://hindsight.fragfestgaming.com/me/2949c98f43ee05e4fd936c09b9623a91"; got != want {
		t.Fatalf("gen 0: %s, want %s", got, want)
	}
	if got := StatsLink("https://hindsight.fragfestgaming.com", "0123456789abcdef0123456789abcdef", 1); !strings.HasSuffix(got, "/me/86caad421fd9df66e1e8df729e794f55") {
		t.Fatalf("gen 1: %s", got)
	}
}

// Uploads say which stats link is current (the addon's statsGen), and the window shows the link.
func TestUploadsCarryTheStatsLinkGeneration(t *testing.T) {
	fs := &fakeServer{etag: `"v1"`}
	srv := httptest.NewServer(fs.handler())
	defer srv.Close()
	wowDir, sv, _ := fakeWoW(t)
	writeSV(t, sv, []int{1}, true)
	data, _ := os.ReadFile(sv)
	withGen := strings.Replace(string(data), "[\"sendKey\"]", "[\"statsGen\"] = 3,\r\n[\"sendKey\"]", 1)
	if err := os.WriteFile(sv, []byte(withGen), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(sv, old, old)
	s, _ := newTestSyncer(t, srv.URL, wowDir)
	if err := s.RunOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	gens := append([]string(nil), fs.gens...)
	fs.mu.Unlock()
	if len(gens) == 0 || gens[0] != "3" {
		t.Fatalf("X-Hindsight-Stats-Gen = %v, want 3", gens)
	}
	links := s.Status().StatsLinks
	if len(links) != 1 || links[0] != StatsLink(srv.URL, testAddonKey, 3) {
		t.Fatalf("stats links = %v", links)
	}
}
