package scraper

import (
	"errors"
	"fmt"
	"os"
	"time"
)

func touch(path string, now time.Time) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Chtimes(path, now, now)
}

// Alive checks the file a running scraper touches after each heartbeat: it
// must be younger than three heartbeats. It is the container health check.
func Alive(path string, now time.Time) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no heartbeat yet")
	}
	if err != nil {
		return err
	}
	if age := now.Sub(info.ModTime()); age > 3*HeartbeatInterval {
		return fmt.Errorf("last heartbeat %s ago", age.Round(time.Second))
	}
	return nil
}
