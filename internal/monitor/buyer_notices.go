package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The AI buyer's notices (#83, #93 Q5): a product's max or mode changed, the
// spend caps changed, a switch or a stop, a cap that was hit. They are
// written in the transaction of the change (buyer_notices) and sent here, to
// the chat linked to the account when they go out. An account without a chat
// that can get them lets them go.

// buyerNoticeKeep is how long a sent notice is kept.
const buyerNoticeKeep = 30 * 24 * time.Hour

// limitNotices sends the notices waiting.
func (r *buyerRound) limitNotices(ctx context.Context) error {
	if _, err := r.q.DropBuyerNoticesWithoutChat(ctx, r.now); err != nil {
		return err
	}
	if _, err := r.q.DeleteOldBuyerNotices(ctx, r.now.Add(-buyerNoticeKeep)); err != nil {
		return err
	}
	rows, err := r.q.BuyerLimitNoticesToSend(ctx, r.now)
	if err != nil {
		return err
	}
	for _, row := range rows {
		mine, err := r.takeFor(ctx, row.ChatID, row.UserID)
		if errors.Is(err, errBuyerChatWaits) || err == nil && !mine {
			continue
		}
		if err != nil {
			return err
		}
		lang, ok := i18n.Parse(row.Language)
		if !ok {
			lang = i18n.Default
		}
		product := ""
		if row.Product != nil {
			product = *row.Product
		}
		text := limitNoticeText(lang, row.Kind, row.Data, product)
		if text != "" {
			if err := r.t.ForChat(row.ChatID).SendPlain(ctx, text); err != nil {
				if _, err := r.refusal(ctx, row.ChatID, err); err != nil && !errors.Is(err, errBuyerChatWaits) {
					return err
				}
				continue
			}
		}
		if err := r.q.MarkBuyerNoticeSent(ctx, db.MarkBuyerNoticeSentParams{ID: row.ID, Now: r.now}); err != nil {
			return err
		}
	}
	return nil
}

// limitNoticeText is a notice in lang; "" for one it doesn't know.
func limitNoticeText(lang i18n.Lang, kind string, raw []byte, product string) string {
	var data struct {
		Via          string `json:"via"`
		Cap          string `json:"cap"`
		ModeBefore   string `json:"mode_before"`
		Mode         string `json:"mode"`
		MaxBefore    *int64 `json:"max_before"`
		Max          *int64 `json:"max"`
		BidMaxBefore *int64 `json:"bid_max_before"`
		BidMax       *int64 `json:"bid_max"`
		// Absent in a notice from before: no change.
		PayBefore  *bool  `json:"pay_before"`
		Pay        *bool  `json:"pay"`
		BidBefore  *bool  `json:"bid_before"`
		Bid        *bool  `json:"bid"`
		DayBefore  *int64 `json:"day_before"`
		Day        *int64 `json:"day"`
		WeekBefore *int64 `json:"week_before"`
		Week       *int64 `json:"week"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	if product == "" {
		product = i18n.T(lang, "buyer.tg.notice.product")
	}
	amount := func(c *int64) string {
		if c == nil {
			return i18n.T(lang, "buyer.tg.notice.none")
		}
		return i18n.Euro(lang, *c)
	}
	mode := func(m string) string {
		switch m {
		case "off", "ask", "auto":
			return i18n.T(lang, "buyer.tg.notice.mode."+m)
		}
		return m
	}
	via := func(v string) string {
		switch v {
		case "dashboard", "telegram", "mcp":
			return i18n.T(lang, "buyer.tg.notice.via."+v)
		}
		return v
	}
	switch kind {
	case "rules":
		var parts []string
		if data.ModeBefore != data.Mode {
			parts = append(parts, i18n.T(lang, "buyer.tg.notice.rules_mode", mode(data.ModeBefore), mode(data.Mode)))
		}
		if !sameCents(data.MaxBefore, data.Max) {
			parts = append(parts, i18n.T(lang, "buyer.tg.notice.rules_max", amount(data.MaxBefore), amount(data.Max)))
		}
		if !sameCents(data.BidMaxBefore, data.BidMax) {
			parts = append(parts, i18n.T(lang, "buyer.tg.notice.rules_bid_max", amount(data.BidMaxBefore), amount(data.BidMax)))
		}
		if switched(data.BidBefore, data.Bid) {
			parts = append(parts, onOff(lang, "buyer.tg.notice.rules_bid", *data.Bid))
		}
		if switched(data.PayBefore, data.Pay) {
			parts = append(parts, onOff(lang, "buyer.tg.notice.rules_pay", *data.Pay))
		}
		return i18n.T(lang, "buyer.tg.notice.rules", product, strings.Join(parts, ", "))
	case "caps":
		return i18n.T(lang, "buyer.tg.notice.caps", amount(data.DayBefore), amount(data.Day), amount(data.WeekBefore), amount(data.Week))
	case "stopped", "resumed":
		return i18n.T(lang, "buyer.tg.notice."+kind, via(data.Via))
	case "enabled", "disabled", "all_stopped", "all_resumed":
		return i18n.T(lang, "buyer.tg.notice."+kind)
	case "product_paused", "product_resumed":
		return i18n.T(lang, "buyer.tg.notice."+kind, product)
	case "cap_hit":
		switch data.Cap {
		case "open", "messages", "bids", "spend":
			return i18n.T(lang, "buyer.tg.notice.cap."+data.Cap)
		}
	}
	return ""
}

// switched reports whether a rules notice says a switch changed.
func switched(before, after *bool) bool { return before != nil && after != nil && *before != *after }

// onOff is a switch's part of a rules notice: key.on or key.off.
func onOff(lang i18n.Lang, key string, on bool) string {
	if on {
		return i18n.T(lang, key+".on")
	}
	return i18n.T(lang, key+".off")
}

func sameCents(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
