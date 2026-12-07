package sim

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// lockedBuffer is a log the sender, the inbox reader and the worker write
// to at once.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureLogs sends the default logger to a buffer until the test ends.
func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	logs := &lockedBuffer{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	return logs
}

// checkNoTexts fails when a message of the runs, ours or the seller's, is in
// the logs (#83): the log says what happened, the database what was said.
func checkNoTexts(t *testing.T, logs *lockedBuffer, runs []Run) {
	t.Helper()
	// Today nothing on this path logs at all; the check is there for what
	// logs later.
	out := logs.String()
	for _, run := range runs {
		texts := []string{}
		for _, m := range run.Transcript.Received {
			texts = append(texts, m.Text)
		}
		for _, e := range run.Transcript.Events {
			texts = append(texts, e.Body)
		}
		for _, text := range texts {
			// Short texts ("Ok") could appear by chance; a sentence can't.
			if len(text) >= 12 && strings.Contains(out, text) {
				t.Errorf("%q is in the logs", text)
			}
		}
	}
}
