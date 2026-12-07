package scraper

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAliveFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alive")
	now := time.Now()
	if Alive(path, now) == nil {
		t.Fatal("alive without a heartbeat")
	}
	if err := touch(path, now); err != nil {
		t.Fatal(err)
	}
	if err := Alive(path, now.Add(HeartbeatInterval)); err != nil {
		t.Fatal(err)
	}
	if Alive(path, now.Add(4*HeartbeatInterval)) == nil {
		t.Fatal("alive after missing three heartbeats")
	}
}
