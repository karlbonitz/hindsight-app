//go:build !windows

package main

import "testing"

func TestOnlyOneCopyRuns(t *testing.T) {
	dir := t.TempDir()
	release, ok := singleInstanceIn(dir)
	if !ok {
		t.Fatal("the first copy didn't get the lock")
	}
	if _, ok := singleInstanceIn(dir); ok {
		t.Error("a second copy got the lock too")
	}
	release()
	again, ok := singleInstanceIn(dir)
	if !ok {
		t.Error("the lock wasn't let go")
	}
	again()
}
