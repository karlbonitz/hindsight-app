package main

import (
	"strings"
	"sync"
)

// activity keeps the last log lines in memory for the app window's live feed. The logger writes to
// it and to the log file.
type activity struct {
	mu    sync.Mutex
	lines []string
	part  string // a line not finished yet
	max   int
}

func newActivity(max int) *activity { return &activity{max: max} }

func (a *activity) Write(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	text := a.part + string(p)
	parts := strings.Split(text, "\n")
	a.part = parts[len(parts)-1]
	for _, line := range parts[:len(parts)-1] {
		if line == "" {
			continue
		}
		a.lines = append(a.lines, line)
	}
	if over := len(a.lines) - a.max; over > 0 {
		a.lines = append([]string(nil), a.lines[over:]...)
	}
	return len(p), nil
}

// Lines returns the kept lines, newest last.
func (a *activity) Lines() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.lines...)
}
