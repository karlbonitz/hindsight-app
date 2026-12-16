package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// State survives restarts: what has been uploaded and which crowd data we have.
type State struct {
	WoWPath         string            `json:"wowPath,omitempty"` // a WoW folder that worked before
	Uploaded        map[string]int64  `json:"uploaded"`          // addon install id -> last uploaded record id
	TotalUploaded   int64             `json:"totalUploaded"`     // records uploaded, all time
	LastUpload      time.Time         `json:"lastUpload,omitempty"`
	LastUploadCount int               `json:"lastUploadCount,omitempty"`
	CrowdETag       string            `json:"crowdEtag,omitempty"`
	CrowdBuild      int               `json:"crowdBuild,omitempty"`
	CrowdChecked    time.Time         `json:"crowdChecked,omitempty"`
	AutostartSet    bool              `json:"autostartSet,omitempty"` // first-run "start with Windows" done
	NoAutoUpdate    bool              `json:"noAutoUpdate,omitempty"` // the player switched automatic updates off
	Tokens          map[string]string `json:"tokens,omitempty"`       // install id -> the server's token for it (proof it's ours)

	// Chosen in the app window.
	Folders []string `json:"folders,omitempty"` // WoW folders the player added by hand
	Ignored []string `json:"ignored,omitempty"` // found automatically, but the player took them off the list
	Paused  bool     `json:"paused,omitempty"`  // no automatic syncing (Sync now still works)
	// The player switched sharing off: nothing is uploaded (crowd data still comes down).
	NoSharing bool `json:"noSharing,omitempty"`
}

func appDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "Hindsight")
	return dir, os.MkdirAll(dir, 0o755)
}

func loadState(path string) (*State, error) {
	s := &State{Uploaded: map[string]int64{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		// A damaged state file only means re-checking: uploads are idempotent on the server.
		return &State{Uploaded: map[string]int64{}}, nil
	}
	if s.Uploaded == nil {
		s.Uploaded = map[string]int64{}
	}
	return s, nil
}

func (s *State) save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// Write to a temp file in the same folder, then rename: readers never see half a file.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hindsight-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
