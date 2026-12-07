package web

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/store"
)

// burst sends n requests at once and returns how many password hashes they
// ran.
func burst(n int, send func(i int)) int64 {
	before := store.PasswordHashes()
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { send(i) })
	}
	wg.Wait()
	return store.PasswordHashes() - before
}

// A burst of reset confirms with one link counts as sign-in attempts before
// any hash: at most loginAttempts of them are hashed (#119).
func TestResetConfirmBurstIsLimited(t *testing.T) {
	roomyHashes(t)
	h, m, user := resetApp(t)
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != http.StatusAccepted {
		t.Fatal(w.Code, w.Body)
	}
	token := resetToken.FindStringSubmatch(emailTexts(t, m, user)[0])[1]
	hashes := burst(3*loginAttempts, func(i int) {
		signedOutPost(h, "/api/password-reset/confirm", fmt.Sprintf(`{"token":%q,"password":"burst password %d"}`, token, i), "localhost")
	})
	if hashes > loginAttempts {
		t.Fatalf("%d reset confirms at once ran %d hashes, want at most %d", 3*loginAttempts, hashes, loginAttempts)
	}
}

// The same for the sign-up link confirmed in another browser, with wrong
// passwords (#119).
func TestSignupLinkConfirmBurstIsLimited(t *testing.T) {
	roomyHashes(t)
	h, m := signupApp(t)
	newBrowser(h, "nl").post("/api/signup", `{"email":"burst@voorbeeld.nl","password":"long enough pw"}`)
	_, link := lastCode(t, m, "burst@voorbeeld.nl")
	if link == "" {
		t.Fatal("no link in the email")
	}
	hashes := burst(3*loginAttempts, func(i int) {
		newBrowser(h, "nl").post("/api/signup/link/confirm", fmt.Sprintf(`{"token":%q,"password":"wrong password %d"}`, link, i))
	})
	if hashes > loginAttempts {
		t.Fatalf("%d link confirms at once ran %d hashes, want at most %d", 3*loginAttempts, hashes, loginAttempts)
	}
	// The right one still works once the lockout is over.
	execSQL(t, m.Store, `DELETE FROM login_attempts`)
	if w := newBrowser(h, "nl").post("/api/signup/link/confirm", fmt.Sprintf(`{"token":%q,"password":"long enough pw"}`, link)); w.Code != 200 {
		t.Fatalf("the right password after the burst: %d %s", w.Code, w.Body)
	}
}

// While every hash slot is taken and the queue is full, sign-in answers 503
// with Retry-After and a translated "try again" text, and the attempt doesn't
// count toward the lockout.
func TestSignInAnswersBusyWhenTheHashesAreFull(t *testing.T) {
	m := testManager(t)
	testUser(t, m)
	h := AppHandler(m)
	slots, wait, queue := store.HashSlots, store.HashWait, store.HashQueue
	t.Cleanup(func() { store.SetHashLimits(slots, wait, queue) })
	store.SetHashLimits(1, 20*time.Millisecond, 0)
	release, err := store.AcquireHash(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	for range loginAttempts + 1 {
		w := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"correct horse battery"}`, token, "")
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || codeOf(w) != "web.hash_busy" {
			t.Fatalf("with no slot: %d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
		}
	}
	release()
	if w := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"correct horse battery"}`, token, ""); w.Code != 200 {
		t.Fatalf("with a slot again: %d %s (the 503s counted as attempts?)", w.Code, w.Body)
	}
}

// roomyHashes lets a test's requests sent at once wait as long as they need
// for a hash slot: on a small CI machine some would get the 503 otherwise,
// which isn't what those tests are about.
func roomyHashes(t *testing.T) {
	t.Helper()
	slots, wait, queue := store.HashSlots, store.HashWait, store.HashQueue
	t.Cleanup(func() { store.SetHashLimits(slots, wait, queue) })
	store.SetHashLimits(slots, time.Minute, 1000)
}
