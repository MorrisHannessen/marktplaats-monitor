package scraper

import (
	"os"
	"testing"

	"marktplaats-monitor/internal/testkit"
)

// Most tests here need Postgres and MongoDB; see internal/testkit.
func TestMain(m *testing.M) {
	code := m.Run()
	testkit.DropTemplate()
	os.Exit(code)
}
