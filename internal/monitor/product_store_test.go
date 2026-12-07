package monitor

import (
	"testing"
)

// The app makes no watch of its own at startup: products exist only because an
// account added them, and a restart adds none.
func TestStartingTheAppMakesNoWatch(t *testing.T) {
	s := testStore(t)
	m, err := NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	if m.Store.WatchID != "" {
		t.Fatalf("started on watch %s", m.Store.WatchID)
	}
	var watches int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM watches`).Scan(&watches); err != nil {
		t.Fatal(err)
	}
	if watches != 0 {
		t.Fatalf("%d watches after starting", watches)
	}
}
