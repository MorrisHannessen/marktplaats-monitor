package session

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"time"
)

// keepAlivePath is a light read the site itself polls: the unread count in the
// header.
const keepAlivePath = "/header/messages/message-count"

// Keeper keeps the usable sessions alive: a session nothing used for about
// Every gets one light read, which also takes in rotated cookies. A session
// found gone or blocked gets that status; the Telegram sender tells the user.
type Keeper struct {
	Manager *Manager
	// Every is how long a session may go unused; each round picks a time
	// within Jitter of it.
	Every, Jitter time.Duration
	// Tick is how often the keeper looks.
	Tick time.Duration
	// Lock runs fn unless another web copy keeps the sessions alive now.
	Lock func(ctx context.Context, fn func() error) (bool, error)
	// Rand returns a number in [0, n); nil uses math/rand.
	Rand func(n int64) int64
	Log  *slog.Logger
}

// Run keeps the sessions alive until ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	tick := k.Tick
	if tick <= 0 {
		tick = time.Minute
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if err := k.Once(ctx); err != nil && ctx.Err() == nil {
			k.logger().Error("marktplaats sessions: keep-alive", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Once keeps alive the sessions that are due.
func (k *Keeper) Once(ctx context.Context) error {
	if !k.Manager.Live {
		return nil // MARKTPLAATS_SESSION_LIVE is off: nothing to keep alive
	}
	_, err := k.Lock(ctx, func() error {
		before := k.Manager.now().Add(-k.wait())
		users, err := k.Manager.Store.SessionsToKeepAlive(ctx, before)
		if err != nil {
			return err
		}
		for _, user := range users {
			if ctx.Err() != nil {
				return nil
			}
			k.keepAlive(ctx, user)
		}
		return nil
	})
	return err
}

// wait is Every, moved by up to Jitter either way.
func (k *Keeper) wait() time.Duration {
	if k.Jitter <= 0 {
		return k.Every
	}
	n := int64(2*k.Jitter) + 1
	var r int64
	if k.Rand != nil {
		r = k.Rand(n)
	} else {
		r = rand.Int64N(n)
	}
	return k.Every - k.Jitter + time.Duration(r)
}

// keepAlive sends the light read on one session. What went wrong is logged by
// kind only.
func (k *Keeper) keepAlive(ctx context.Context, user string) {
	s, err := k.Manager.For(ctx, user)
	if err != nil {
		k.result(user, err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, keepAlivePath, nil)
	if err != nil {
		k.result(user, err)
		return
	}
	resp, err := s.Do(ctx, req)
	if err == nil {
		closeBody(resp)
	}
	k.result(user, err)
}

func (k *Keeper) result(user string, err error) {
	switch {
	case err == nil:
	case errors.Is(err, ErrNeedsLogin):
		k.logger().Info("marktplaats session needs a new login", "user", user)
	case errors.Is(err, ErrBlocked):
		k.logger().Warn("marktplaats session blocked", "user", user)
	case errors.Is(err, ErrChallenge), errors.Is(err, ErrRateLimited), errors.Is(err, ErrDayCap):
	default:
		k.logger().Warn("marktplaats session: keep-alive failed", "user", user, "error", err)
	}
}

func (k *Keeper) logger() *slog.Logger {
	if k.Log != nil {
		return k.Log
	}
	return slog.Default()
}
