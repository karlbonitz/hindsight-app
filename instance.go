package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// instance.json in the settings folder says where the running Hindsight's window server listens.
// A second start (the Start menu entry, "Uninstall" in Settings → Apps) asks it to show its window
// instead of running twice. The next start reuses the port and key, so a window that is already
// open keeps working after an update or the install hand-over.
type instanceInfo struct {
	PID     int    `json:"pid"`
	Port    int    `json:"port"`
	Key     string `json:"key"`
	Version string `json:"version"`
}

func instancePath(dir string) string { return filepath.Join(dir, "instance.json") }

func readInstance(dir string) (instanceInfo, bool) {
	var info instanceInfo
	data, err := os.ReadFile(instancePath(dir))
	if err != nil || json.Unmarshal(data, &info) != nil || info.Port <= 0 || len(info.Key) < 32 {
		return instanceInfo{}, false
	}
	return info, true
}

func writeInstance(dir string, info instanceInfo) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(instancePath(dir), data)
}

// askRunning asks a running Hindsight to show its window on page. True if one answered.
func askRunning(dir, page string) bool {
	info, ok := readInstance(dir)
	if !ok {
		return false
	}
	allowForeground() // let it bring its window to the front
	body, _ := json.Marshal(map[string]string{"page": page})
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(info.Port)+"/api/show", bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(keyHeader, info.Key)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
