package web

import (
	"os"
	"testing"
	"time"

	"marktplaats-monitor/internal/testkit"
)

// Most tests here need Postgres and MongoDB; see internal/testkit.
func TestMain(m *testing.M) {
	// Account maken waits a second so the time says nothing; not in tests.
	signupAnswerTime = 50 * time.Millisecond
	code := m.Run()
	testkit.DropTemplate()
	os.Exit(code)
}
