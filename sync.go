package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	batchSize       = 1000
	settleTime      = 2 * time.Second  // WoW may still be writing a file this fresh
	crowdCheckEvery = 15 * time.Minute // look for new crowd data this often
)

// Status is what the tray shows.
type Status struct {
	Roots         []string
	LastSync      time.Time
	LastUpload    time.Time
	LastUploaded  int
	TotalUploaded int64
	CrowdBuild    int
	Err           string
	Busy          bool
	StatsLinks    []string // each account's private stats page
}

type fileStamp struct {
	mod  time.Time
	size int64
}

// Syncer uploads new Hindsight records and keeps the addon's crowd data current.
type Syncer struct {
	client    *Client
	state     *State
	statePath string
	cachePath string // last downloaded crowd file
	roots     []string
	log       *log.Logger
	dryRun    bool

	mu     sync.Mutex
	seen   map[string]fileStamp
	status Status

	relayInstalls map[string]bool   // installs this computer carries records for (for the marker's relayDone)
	ownInstalls   map[string]bool   // the accounts' own installs here (for the marker's sent)
	statsLinks    map[string]string // install -> its private stats page (made from the addon's key)

	// Saved-variables files whose install the server refuses (HTTP 403), with its answer. Their WoW
	// folder gets no marker, so the addon doesn't count on this app and asks the player to send their
	// records another way. Forgotten when the server takes an upload for the file again (or the app
	// restarts: the first pass asks the server again before writing any marker).
	refused map[string]error
}

func NewSyncer(client *Client, state *State, dir string, roots []string, logger *log.Logger) *Syncer {
	s := &Syncer{
		client:    client,
		state:     state,
		statePath: filepath.Join(dir, "state.json"),
		cachePath: filepath.Join(dir, "crowd.lua"),
		roots:     roots,
		log:       logger,
		seen:      map[string]fileStamp{},

		relayInstalls: map[string]bool{},
		ownInstalls:   map[string]bool{},
		statsLinks:    map[string]string{},
		refused:       map[string]error{},
	}
	s.status = Status{Roots: roots, TotalUploaded: state.TotalUploaded, LastUpload: state.LastUpload,
		LastUploaded: state.LastUploadCount, CrowdBuild: state.CrowdBuild}
	return s
}

func (s *Syncer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Roots = append([]string(nil), s.status.Roots...)
	for _, link := range s.statsLinks {
		st.StatsLinks = append(st.StatsLinks, link)
	}
	sort.Strings(st.StatsLinks)
	return st
}

func (s *Syncer) setStatus(f func(*Status)) {
	s.mu.Lock()
	f(&s.status)
	s.mu.Unlock()
}

// accountFiles lists every account-wide Hindsight.lua under the Forever folders.
func accountFiles(roots []string) []string {
	var files []string
	for _, root := range roots {
		matches, _ := filepath.Glob(filepath.Join(root, "WTF", "Account", "*", "SavedVariables", "Hindsight.lua"))
		files = append(files, matches...)
	}
	sort.Strings(files)
	return files
}

// SetRoots changes the WoW folders watched (the player added or removed one in the app window).
// Every file is read again on the next pass.
func (s *Syncer) SetRoots(roots []string) {
	s.roots = roots
	s.mu.Lock()
	s.seen = map[string]fileStamp{}
	s.status.Roots = append([]string(nil), roots...)
	s.mu.Unlock()
}

type crowdMode int

const (
	crowdAuto crowdMode = iota // when something was uploaded, or every crowdCheckEvery
	crowdSkip                  // upload only
	crowdNow                   // check now, and download in full even if we have the latest
)

// RunOnce does one pass. force re-reads every file and re-checks crowd data now.
func (s *Syncer) RunOnce(ctx context.Context, force bool) error {
	return s.run(ctx, force, true, crowdAuto)
}

// RunUpload uploads whatever is new in every file now, without checking crowd data.
func (s *Syncer) RunUpload(ctx context.Context) error { return s.run(ctx, true, true, crowdSkip) }

// RunCrowd downloads the latest crowd data in full and installs it, uploading nothing.
func (s *Syncer) RunCrowd(ctx context.Context) error { return s.run(ctx, false, false, crowdNow) }

func (s *Syncer) run(ctx context.Context, force, upload bool, crowd crowdMode) error {
	s.setStatus(func(st *Status) { st.Busy = true })
	defer s.setStatus(func(st *Status) { st.Busy = false; st.LastSync = time.Now() })

	var errs []error
	uploaded := 0
	if upload && !s.state.NoSharing {
		for _, path := range accountFiles(s.roots) {
			n, err := s.syncFile(ctx, path, force)
			uploaded += n
			if err != nil {
				errs = append(errs, err)
			}
		}
	}

	check := crowd == crowdNow || (crowd == crowdAuto && (force || uploaded > 0 || time.Since(s.state.CrowdChecked) > crowdCheckEvery))
	if !s.dryRun && check {
		if crowd == crowdNow {
			s.state.CrowdETag = "" // in full: also repairs a damaged copy
		}
		if err := s.refreshCrowd(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if !s.dryRun {
		if err := s.installCrowd(); err != nil {
			errs = append(errs, err)
		}
		if s.state.NoSharing {
			// No uploads from here: the addon must not count on this app to carry records.
			if err := s.removeMarkers(); err != nil {
				errs = append(errs, err)
			}
		} else if err := s.installMarker(); err != nil {
			errs = append(errs, err)
		}
	}

	err := errors.Join(errs...)
	// A refused install isn't asked again until WoW rewrites its file, but the window keeps saying so.
	var refusal error
	if !s.state.NoSharing {
		refusal = s.refusal(s.roots...)
	}
	s.setStatus(func(st *Status) {
		st.Err = ""
		if err != nil {
			st.Err = err.Error()
		} else if refusal != nil {
			st.Err = refusal.Error()
		}
	})
	return err
}

// refusal returns the server's refusal of an install whose saved data is in one of roots (nil: none).
func (s *Syncer) refusal(roots ...string) error {
	for _, path := range accountFiles(roots) {
		if err := s.refused[path]; err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) syncFile(ctx context.Context, path string, force bool) (int, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, nil // gone since the glob: nothing to do
	}
	stamp := fileStamp{info.ModTime(), info.Size()}
	s.mu.Lock()
	prev, known := s.seen[path]
	s.mu.Unlock()
	if !force && known && prev == stamp {
		return 0, nil
	}
	if time.Since(stamp.mod) < settleTime {
		return 0, nil // WoW is probably still writing it; next pass
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", path, err)
	}
	n, err := s.uploadFrom(ctx, path, data)
	switch {
	case errors.As(err, new(*ForbiddenError)):
		s.refused[path] = err
	case n > 0: // the server took records for this install
		delete(s.refused, path)
	}
	// Any other failure (network, 5xx, 429, 400) leaves the install as it was: refused or not.
	if err == nil || errors.As(err, new(*RejectedError)) || errors.As(err, new(*parseError)) || errors.As(err, new(*ForbiddenError)) {
		// Done with this version of the file. A rejected or unreadable file isn't retried until WoW rewrites it.
		s.mu.Lock()
		s.seen[path] = stamp
		s.mu.Unlock()
	}
	return n, err
}

type parseError struct{ err error }

func (e *parseError) Error() string { return e.err.Error() }

var installRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// The addon's key (addon 0.5+): a secret it makes once and never shares in game. Showing it with
// uploads lets the player also send records by code from the website (and lets this app take over
// an install whose records so far came that way).
var addonKeyRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// pendingRecords returns the records in list with an id above last, oldest first.
func pendingRecords(list []any, last int64) []map[string]any {
	var out []map[string]any
	for _, item := range list {
		rec, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := rec["id"].(float64); ok && int64(id) > last {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["id"].(float64) < out[j]["id"].(float64) })
	return out
}

func maxID(recs []map[string]any) int64 { return int64(recs[len(recs)-1]["id"].(float64)) }

// collected is what one SavedVariables file would send: this account's own records (unless sharing
// is off in the addon) and the records it carries for other players, each above what was uploaded.
type collected struct {
	install    string
	key        string // the addon's key, if this addon has one
	gen        int    // the private stats link's generation (addon 0.7.0+: /hs newlink raises it)
	sharingOff bool
	own        []map[string]any
	carried    []RelayGroup
	carriedMax []int64
	relayed    []string // other players' installs in the file's relay list
}

// collect reads one file's pending records without sending anything. nil: no Hindsight data in it.
func (s *Syncer) collect(path string, data []byte) (*collected, error) {
	vars, err := ParseSavedVariables(data)
	if err != nil {
		return nil, &parseError{fmt.Errorf("%s: %w", path, err)}
	}
	db, _ := vars["HindsightDB"].(map[string]any)
	if db == nil {
		return nil, nil
	}
	install, _ := db["installId"].(string)
	if !installRe.MatchString(install) {
		return nil, nil
	}
	c := &collected{install: install}
	if key, _ := db["sendKey"].(string); addonKeyRe.MatchString(key) {
		c.key = key
		if g, ok := db["statsGen"].(float64); ok && g >= 0 && g <= 1e6 && g == math.Floor(g) {
			c.gen = int(g)
		}
		s.mu.Lock()
		s.statsLinks[install] = StatsLink(s.client.base, key, c.gen)
		s.mu.Unlock()
	}

	if settings, _ := db["settings"].(map[string]any); settings != nil && settings["contribute"] == false {
		c.sharingOff = true
	} else {
		outbox, _ := db["outbox"].([]any)
		c.own = pendingRecords(outbox, s.state.Uploaded[install])
	}

	// Carried records, grouped by the player (install) they belong to.
	byInstall := map[string][]any{}
	relay, _ := db["relay"].([]any)
	for _, item := range relay {
		rec, ok := item.(map[string]any)
		if !ok {
			continue
		}
		inst, _ := rec["inst"].(string)
		if !installRe.MatchString(inst) || inst == install {
			continue
		}
		if byInstall[inst] == nil {
			c.relayed = append(c.relayed, inst)
		}
		clean := make(map[string]any, len(rec))
		for k, v := range rec {
			if k != "inst" {
				clean[k] = v
			}
		}
		byInstall[inst] = append(byInstall[inst], clean)
	}
	insts := make([]string, 0, len(byInstall))
	for inst := range byInstall {
		insts = append(insts, inst)
	}
	sort.Strings(insts)
	for _, inst := range insts {
		recs := pendingRecords(byInstall[inst], s.state.Uploaded[inst])
		if len(recs) == 0 {
			continue
		}
		list := make([]any, len(recs))
		for i, r := range recs {
			list[i] = r
		}
		c.carried = append(c.carried, RelayGroup{Install: inst, Records: list})
		c.carriedMax = append(c.carriedMax, maxID(recs))
	}
	return c, nil
}

// uploadFrom uploads what the server hasn't seen from one SavedVariables file.
func (s *Syncer) uploadFrom(ctx context.Context, path string, data []byte) (int, error) {
	c, err := s.collect(path, data)
	if err != nil || c == nil {
		return 0, err
	}
	for _, inst := range c.relayed {
		s.relayInstalls[inst] = true
	}
	if c.install != "" {
		s.ownInstalls[c.install] = true
	}
	if c.sharingOff {
		s.log.Printf("sharing is switched off in the addon for this account: not uploading its own records")
	}
	install, key, own, carried, carriedMax := c.install, c.key, c.own, c.carried, c.carriedMax
	if len(own) == 0 && len(carried) == 0 {
		return 0, nil
	}
	if s.dryRun {
		n := 0
		for _, g := range carried {
			n += len(g.Records)
		}
		s.log.Printf("dry run: %d own records and %d carried for %d other players would be uploaded", len(own), n, len(carried))
		return 0, nil
	}

	total := 0
	addon := ""
	if len(own) > 0 {
		addon, _ = own[len(own)-1]["av"].(string)
	}
	for start := 0; start < len(own); start += batchSize {
		batch := own[start:min(start+batchSize, len(own))]
		records := make([]any, len(batch))
		for i, r := range batch {
			records[i] = r
		}
		res, err := s.client.Upload(ctx, install, s.state.Tokens[install], key, c.gen, addon, records, nil)
		if err != nil {
			return total, s.explain(err)
		}
		s.keepToken(install, res.Token)
		s.state.Uploaded[install] = maxID(batch)
		s.state.TotalUploaded += int64(res.Accepted)
		total += len(batch)
		s.log.Printf("uploaded %d records (%d new, %d already there, %d refused)", len(batch), res.Accepted, res.Duplicates, res.Rejected)
	}

	// Carried groups go together, up to batchSize records per request (a group is never split).
	for start := 0; start < len(carried); {
		end, count := start, 0
		for end < len(carried) && (count == 0 || count+len(carried[end].Records) <= batchSize) {
			count += len(carried[end].Records)
			end++
		}
		res, err := s.client.Upload(ctx, install, s.state.Tokens[install], key, c.gen, addon, nil, carried[start:end])
		if err != nil {
			return total, s.explain(err)
		}
		s.keepToken(install, res.Token)
		for i := start; i < end; i++ {
			s.state.Uploaded[carried[i].Install] = carriedMax[i]
		}
		s.state.TotalUploaded += int64(res.Accepted)
		total += count
		s.log.Printf("uploaded %d records carried for %d other players (%d new, %d already there)", count, end-start, res.Accepted, res.Duplicates)
		start = end
	}

	s.state.LastUpload = time.Now()
	s.state.LastUploadCount = total
	if err := s.state.save(s.statePath); err != nil {
		s.log.Printf("saving state: %v", err)
	}
	s.setStatus(func(st *Status) {
		st.LastUpload = s.state.LastUpload
		st.LastUploaded = total
		st.TotalUploaded = s.state.TotalUploaded
	})
	return total, nil
}

// keepToken saves the token the server hands out when this uploader claims an install.
func (s *Syncer) keepToken(install, token string) {
	if token == "" {
		return
	}
	if s.state.Tokens == nil {
		s.state.Tokens = map[string]string{}
	}
	s.state.Tokens[install] = token
	s.log.Printf("this uploader is now registered for install %s", install)
	if err := s.state.save(s.statePath); err != nil {
		s.log.Printf("saving state: %v", err)
	}
}

// explain adds what to do when the server refuses this install.
func (s *Syncer) explain(err error) error {
	var f *ForbiddenError
	if errors.As(err, &f) {
		s.log.Printf("%v. Until that's sorted out, the addon stops counting on this app: from your next login or /reload "+
			"it asks you to send this account's records with /hs send, so none are lost. If Hindsight doesn't run "+
			"on another computer for this account, ask on the Hindsight website to have this install reset.", err)
	}
	return err
}

// installMarker writes Data/Uploader.lua into every installed addon: it tells the addon an uploader
// runs here (so it may carry other players' records) and which carried records are already uploaded.
// The sync time is rounded to the hour, so the file only changes when something worth telling does.
// Older addons read this file too: its format stays as it is. A WoW folder with an install the server
// refuses gets none (an earlier one is removed).
func (s *Syncer) installMarker() error {
	var b strings.Builder
	b.WriteString("-- Written by the Hindsight uploader app each time it syncs. Do not edit.\n")
	b.WriteString("local _, ns = ...\n\nns.Uploader = {\n")
	fmt.Fprintf(&b, "  version = %q,\n", version)
	fmt.Fprintf(&b, "  synced = %d,\n", time.Now().Truncate(time.Hour).Unix())
	b.WriteString("  relayDone = {\n")
	insts := make([]string, 0, len(s.relayInstalls))
	for inst := range s.relayInstalls {
		if s.state.Uploaded[inst] > 0 {
			insts = append(insts, inst)
		}
	}
	sort.Strings(insts)
	for _, inst := range insts {
		fmt.Fprintf(&b, "    [%q] = %d,\n", inst, s.state.Uploaded[inst])
	}
	b.WriteString("  },\n")
	// The accounts' own records up to this id are on the server (0.7.1+; older addons ignore it): the
	// addon's send and relay marks follow it, not "everything", so records the server never took (it
	// refused the install, say) are still offered for /hs send.
	b.WriteString("  sent = {\n")
	own := make([]string, 0, len(s.ownInstalls))
	for inst := range s.ownInstalls {
		if s.state.Uploaded[inst] > 0 {
			own = append(own, inst)
		}
	}
	sort.Strings(own)
	for _, inst := range own {
		fmt.Fprintf(&b, "    [%q] = %d,\n", inst, s.state.Uploaded[inst])
	}
	b.WriteString("  },\n}\n")
	marker := []byte(b.String())

	var errs []error
	for _, root := range s.roots {
		addon := filepath.Join(root, "Interface", "AddOns", "Hindsight")
		if _, err := os.Stat(filepath.Join(addon, "Hindsight.toc")); err != nil {
			continue
		}
		// The server refuses an install whose addon is here: that addon must not count on this app
		// (it would stop asking the player to send its records), so it gets no marker at all.
		if s.refusal(root) != nil {
			removed, err := removeMarker(root)
			if err != nil {
				errs = append(errs, err)
			} else if removed {
				s.log.Printf("the addon in %s no longer counts on this app, as the server refuses its records", root)
			}
			continue
		}
		target := filepath.Join(addon, "Data", "Uploader.lua")
		if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, marker) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := writeFileAtomic(target, marker); err != nil {
			errs = append(errs, fmt.Errorf("writing the uploader marker in %s: %w", root, err))
		}
	}
	return errors.Join(errs...)
}

// removeMarkers deletes Data/Uploader.lua from every installed addon (sharing switched off).
func (s *Syncer) removeMarkers() error {
	var errs []error
	for _, root := range s.roots {
		if _, err := removeMarker(root); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// removeMarker deletes Data/Uploader.lua from the addon in root. removed: there was one.
func removeMarker(root string) (removed bool, err error) {
	marker := filepath.Join(root, "Interface", "AddOns", "Hindsight", "Data", "Uploader.lua")
	if err := os.Remove(marker); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *Syncer) refreshCrowd(ctx context.Context) error {
	etag := s.state.CrowdETag
	if _, err := os.Stat(s.cachePath); err != nil {
		etag = "" // no cached copy: download in full
	}
	file, err := s.client.Crowd(ctx, etag)
	if err != nil {
		return err
	}
	s.state.CrowdChecked = time.Now()
	if file.Body != nil {
		if err := writeFileAtomic(s.cachePath, file.Body); err != nil {
			return fmt.Errorf("saving crowd data: %w", err)
		}
		s.state.CrowdETag = file.ETag
		s.state.CrowdBuild = file.Build
		s.log.Printf("downloaded crowd data build %d", file.Build)
	}
	if err := s.state.save(s.statePath); err != nil {
		s.log.Printf("saving state: %v", err)
	}
	s.setStatus(func(st *Status) { st.CrowdBuild = s.state.CrowdBuild })
	return nil
}

// installCrowd copies the cached crowd file into every installed Hindsight addon that has a different one.
// It also repairs the file after an addon update put the empty default back.
func (s *Syncer) installCrowd() error {
	crowd, err := os.ReadFile(s.cachePath)
	if err != nil {
		return nil // nothing downloaded yet
	}
	var errs []error
	for _, root := range s.roots {
		addon := filepath.Join(root, "Interface", "AddOns", "Hindsight")
		if _, err := os.Stat(filepath.Join(addon, "Hindsight.toc")); err != nil {
			continue // the addon isn't installed in this WoW
		}
		target := filepath.Join(addon, "Data", "Crowd.lua")
		if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, crowd) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := writeFileAtomic(target, crowd); err != nil {
			errs = append(errs, fmt.Errorf("installing crowd data in %s: %w", root, err))
			continue
		}
		s.log.Printf("installed crowd data build %d into %s (type /reload in game to use it)", s.state.CrowdBuild, root)
	}
	return errors.Join(errs...)
}

// PreviewFile is what one account's saved variables would send right now, for the app window.
type PreviewFile struct {
	File       string           `json:"file"`
	Account    string           `json:"account"`
	Install    string           `json:"install,omitempty"`
	SharingOff bool             `json:"sharingOff,omitempty"`
	Own        []map[string]any `json:"own"`
	Carried    []RelayGroup     `json:"carried"`
	Problem    string           `json:"problem,omitempty"`
}

// Preview lists, per account, exactly the records the next upload would send. Nothing is sent.
func (s *Syncer) Preview() []PreviewFile {
	out := []PreviewFile{}
	for _, path := range accountFiles(s.roots) {
		pf := PreviewFile{
			File:    path,
			Account: filepath.Base(filepath.Dir(filepath.Dir(path))),
			Own:     []map[string]any{},
			Carried: []RelayGroup{},
		}
		data, err := os.ReadFile(path)
		if err != nil {
			pf.Problem = err.Error()
			out = append(out, pf)
			continue
		}
		c, err := s.collect(path, data)
		switch {
		case err != nil:
			pf.Problem = err.Error()
		case c != nil:
			pf.Install, pf.SharingOff = c.install, c.sharingOff
			if c.own != nil {
				pf.Own = c.own
			}
			if c.carried != nil {
				pf.Carried = c.carried
			}
		}
		out = append(out, pf)
	}
	return out
}
