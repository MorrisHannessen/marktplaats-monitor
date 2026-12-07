package web

import (
	"net/http"

	"marktplaats-monitor/internal/store"
)

// hashSlot takes one of the process's password-hash slots for this request
// (store.AcquireHash). When none comes free in time, or the client went away
// while it waited, it answers 503 with Retry-After and web.hash_busy, and ok is
// false. Call release as soon as the hashing is done, before any deliberate
// delay. The same for sign-in, sign-up, reset, the first password and every
// password check.
func hashSlot(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	release, err := store.AcquireHash(r.Context())
	if err != nil {
		w.Header().Set("Retry-After", "5")
		apiError(w, r, http.StatusServiceUnavailable, store.ErrHashBusy)
		return nil, false
	}
	return release, true
}
