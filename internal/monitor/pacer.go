package monitor

import (
	"context"
	"sync"
	"time"

	"marktplaats-monitor/internal/marktplaats"
)

// Telegram's FAQ says to stay under one message a second per chat and about 30
// a second for a bot.
const (
	perChatGap = time.Second
	perBotGap  = 40 * time.Millisecond // 25 a second
)

// Pacer keeps to Telegram's limits for everything one web copy sends.
type Pacer struct {
	Now   func() time.Time                           // Tests only.
	Sleep func(context.Context, time.Duration) error // Tests only.

	mu    sync.Mutex
	next  time.Time
	chats map[int64]time.Time
}

// Wait waits until chat may get a message, and takes that turn.
func (p *Pacer) Wait(ctx context.Context, chat int64) error {
	p.mu.Lock()
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	if p.chats == nil {
		p.chats = map[int64]time.Time{}
	}
	at := now
	if p.next.After(at) {
		at = p.next
	}
	if next := p.chats[chat]; next.After(at) {
		at = next
	}
	p.next = at.Add(perBotGap)
	p.chats[chat] = at.Add(perChatGap)
	if len(p.chats) > 1000 {
		for id, next := range p.chats {
			if !next.After(now) {
				delete(p.chats, id)
			}
		}
	}
	p.mu.Unlock()
	if !at.After(now) {
		return ctx.Err()
	}
	if p.Sleep != nil {
		return p.Sleep(ctx, at.Sub(now))
	}
	return marktplaats.WaitContext(ctx, at.Sub(now))
}
