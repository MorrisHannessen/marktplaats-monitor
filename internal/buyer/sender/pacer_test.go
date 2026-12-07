package sender

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats/session"
)

// pages answers the inbox in two pages and records when each request went.
type pages struct {
	mu  sync.Mutex
	now func() time.Time
	at  []time.Time
}

func (p *pages) Do(_ context.Context, r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	p.at = append(p.at, p.now())
	p.mu.Unlock()
	var in struct {
		JSON struct{ Offset int } `json:"json"`
	}
	_ = json.Unmarshal([]byte(r.URL.Query().Get("input")), &in)
	n := 100
	if in.JSON.Offset > 0 {
		n = 1
	}
	chats := make([]map[string]any, n)
	for i := range chats {
		chats[i] = map[string]any{"id": fmt.Sprint(in.JSON.Offset + i)}
	}
	b, _ := json.Marshal(map[string]any{"result": map[string]any{"data": chats}})
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
}

// Every request is paced, a read of two pages too; another account doesn't wait.
func TestThePacerPacesEveryRequest(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	p := &Pacer{Gap: ReadGap, Now: clock, Sleep: func(_ context.Context, d time.Duration) error {
		if d > 0 {
			now = now.Add(d)
		}
		return nil
	}}
	a, b := &pages{now: clock}, &pages{now: clock}
	ctx := context.Background()
	if chats, err := session.NewClient(p.Session(a, "a")).Conversations(ctx); err != nil || len(chats) != 101 {
		t.Fatalf("%d chats, %v", len(chats), err)
	}
	if len(a.at) != 2 || a.at[1].Sub(a.at[0]) != ReadGap {
		t.Fatalf("pages at %v", a.at)
	}
	if _, err := session.NewClient(p.Session(b, "b")).Conversations(ctx); err != nil || !b.at[0].Equal(a.at[1]) {
		t.Errorf("b waited: %v %v", b.at, err)
	}
}

// held is a session whose answer holds its turn until it is read.
type held struct{}

func (held) Do(_ context.Context, r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// One request at a time: a second waits until the first's answer is read,
// and gives up unsent (ErrUnavailable) when its time ends first.
func TestThePacerSendsOneAtATime(t *testing.T) {
	p := &Pacer{Gap: time.Millisecond}
	s := p.Session(held{}, "a")
	req, _ := http.NewRequest(http.MethodGet, "/x", nil)
	first, err := s.Do(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Do(ctx, req); !errors.Is(err, session.ErrUnavailable) {
		t.Fatalf("a second at once: %v", err)
	}
	_ = first.Body.Close()
	second, err := s.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("after the first: %v", err)
	}
	_ = second.Body.Close()
}

// Turn is the same turn Session takes: a second waits for done, and Gap.
func TestATurnWaitsForTheOneBefore(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	var slept time.Duration
	p := &Pacer{Gap: 10 * time.Second, Now: func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error { slept += d; return nil }}
	done, err := p.Turn(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Turn(wait, "a"); !errors.Is(err, session.ErrUnavailable) {
		t.Fatalf("a second turn didn't wait: %v", err)
	}
	if other, err := p.Turn(context.Background(), "b"); err != nil {
		t.Fatal(err)
	} else {
		other()
	}
	done()
	done()
	again, err := p.Turn(context.Background(), "a")
	if err != nil || slept != 10*time.Second {
		t.Fatalf("after done: %v, slept %s", err, slept)
	}
	again()
}
