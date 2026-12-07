package marktplaats

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMoneyExactDecimals(t *testing.T) {
	for _, test := range []struct {
		input string
		cents Money
	}{{"0", 0}, {"249.99", 24999}, {"1.5", 150}, {"12.01", 1201}} {
		var m Money
		if err := json.Unmarshal([]byte(test.input), &m); err != nil || m != test.cents {
			t.Fatalf("%s: %v %d", test.input, err, m)
		}
		b, _ := json.Marshal(m)
		var again Money
		_ = json.Unmarshal(b, &again)
		if again != m {
			t.Fatal("money did not round-trip")
		}
	}
	for _, input := range []string{"-1", "1.001", `"249"`, "1e3", "null"} {
		var m Money
		if json.Unmarshal([]byte(input), &m) == nil {
			t.Errorf("accepted invalid money %s", input)
		}
	}
}
func TestInvalidSearchResponseStops(t *testing.T) {
	for _, body := range []string{`{}`, `{"listings":null}`, `{"listings":[],"hasErrors":true}`, `{"listings":[{"itemId":"bad","title":"PS5","vipUrl":"/v/m1"}]}`, `{"listings":[{"itemId":"m1","title":"PS5","vipUrl":"https://example.com"}]}`} {
		var response searchResponse
		_ = json.Unmarshal([]byte(body), &response)
		_, err := parseProducts(response)
		var requestErr *RequestError
		if !errors.As(err, &requestErr) || !requestErr.Stop {
			t.Errorf("did not stop on %s", body)
		}
	}
	products, err := parseProducts(searchResponse{Listings: json.RawMessage(`[]`)})
	if err != nil || len(products) != 0 {
		t.Fatal("valid empty search rejected")
	}
}
func TestHTTPBackoffAndNoTokenLeak(t *testing.T) {
	for _, code := range []int{403, 429, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "600")
				w.WriteHeader(code)
				io.WriteString(w, `{"parameters":{"retry_after":1800}}`)
			}))
			defer server.Close()
			var result any
			err := RequestJSON(context.Background(), NewHTTPClient(), http.MethodGet, server.URL+"/bot123:SECRET", nil, &result)
			var e *RequestError
			if !errors.As(err, &e) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe or missing error: %v", err)
			}
			if code == 403 && !e.Stop {
				t.Fatal("access denial must stop")
			}
			if code != 403 && e.RetryAfter < 1800*time.Second {
				t.Fatal("server retry delay not honored")
			}
		})
	}
}
func TestHTTPDoesNotFollowRedirect(t *testing.T) {
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer server.Close()
	var v any
	err := RequestJSON(context.Background(), NewHTTPClient(), "GET", server.URL, nil, &v)
	if err == nil || calls.Load() != 0 {
		t.Fatal("followed redirect")
	}
}
func TestRetryAfterHTTPDate(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	if RetryAfter(now.Add(10*time.Minute).Format(http.TimeFormat), now) != 10*time.Minute {
		t.Fatal("HTTP date not honored")
	}
}
