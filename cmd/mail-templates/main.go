// Command mail-templates copies the app's emails (mail.Examples) to Resend,
// as templates to look at there. The app doesn't use them: it writes and
// sends its own emails (docs/OPERATIONS.md, Two providers). Run it after a
// change to the emails, with a Resend API key that has full access:
//
//	RESEND_API_KEY=re_... go run ./cmd/mail-templates
//
// A template with the same name is updated, so running it twice is fine.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"marktplaats-monitor/internal/mail"
)

const api = "https://api.resend.com"

func main() {
	if err := run(context.Background(), os.Getenv("RESEND_API_KEY")); err != nil {
		fmt.Fprintln(os.Stderr, "mail-templates:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("set RESEND_API_KEY to a Resend API key with full access")
	}
	client := &resend{key: key, http: &http.Client{Timeout: 20 * time.Second}}
	var existing struct {
		Data []struct{ ID, Name string } `json:"data"`
	}
	if err := client.do(ctx, http.MethodGet, "/templates?limit=100", nil, &existing); err != nil {
		return err
	}
	ids := map[string]string{}
	for _, t := range existing.Data {
		ids[t.Name] = t.ID
	}
	for _, e := range mail.Examples() {
		name := fmt.Sprintf("%s (%s)", e.Name, e.Lang)
		body := map[string]string{"name": name, "subject": e.Subject, "html": e.HTML, "text": e.Text}
		id, found := ids[name]
		if found {
			if err := client.do(ctx, http.MethodPatch, "/templates/"+id, body, nil); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		} else {
			var created struct{ ID string }
			if err := client.do(ctx, http.MethodPost, "/templates", body, &created); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			id = created.ID
		}
		if err := client.do(ctx, http.MethodPost, "/templates/"+id+"/publish", nil, nil); err != nil {
			return fmt.Errorf("%s: publish: %w", name, err)
		}
		action := "added"
		if found {
			action = "updated"
		}
		fmt.Println(action, name)
	}
	return nil
}

type resend struct {
	key  string
	http *http.Client
}

// do calls Resend's API, and pauses after each call: it takes 2 a second.
func (r *resend) do(ctx context.Context, method, path string, body, out any) error {
	defer time.Sleep(600 * time.Millisecond)
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, api+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+r.key)
	request.Header.Set("Content-Type", "application/json")
	response, err := r.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s: %s", method, path, response.Status, answer)
	}
	if out != nil {
		return json.Unmarshal(answer, out)
	}
	return nil
}
