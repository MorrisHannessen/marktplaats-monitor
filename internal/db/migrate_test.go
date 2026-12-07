package db

import (
	"io/fs"
	"regexp"
	"testing"
)

var (
	migrationName = regexp.MustCompile(`^\d{5}_[a-z0-9_]+\.sql$`)
	// [\r]? because a Windows checkout may turn the line endings into CRLF.
	upSection   = regexp.MustCompile(`(?m)^-- \+goose Up[\r]?$`)
	downSection = regexp.MustCompile(`(?m)^-- \+goose Down[\r]?$`)
)

func TestMigrationFiles(t *testing.T) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !migrationName.MatchString(entry.Name()) {
			t.Errorf("%s: name it NNNNN_what_it_does.sql", entry.Name())
			continue
		}
		body, err := fs.ReadFile(migrationFiles, "migrations/"+entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !upSection.Match(body) || !downSection.Match(body) {
			t.Errorf("%s: needs a -- +goose Up and a -- +goose Down section", entry.Name())
		}
	}
	versions, err := migrationVersions()
	if err != nil {
		t.Fatal(err)
	}
	for i, version := range versions {
		if version != int64(i+1) {
			t.Fatalf("migration versions %v: want 1, 2, 3, … without gaps or duplicates", versions)
		}
	}
	if codeVersion != versions[len(versions)-1] {
		t.Errorf("codeVersion = %d, want the last migration %d", codeVersion, versions[len(versions)-1])
	}
}
