package web

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// askRules are the default rules in "ask me everything": on, so a negotiation
// can start.
func askRules() config.BuyRules {
	r := config.DefaultBuyRules()
	r.Mode = config.BuyModeAsk
	return r
}

// askIn starts a negotiation on item for the admin's product and asks a
// question in it that runs until expires, as the agent would.
func askIn(t *testing.T, st *store.Store, admin, watch, item string, now, expires time.Time) (string, store.Approval) {
	t.Helper()
	ctx := t.Context()
	// The listing as the product saw it: a yes is checked against it (#132).
	mustRecord(t, st.ForWatch(watch), []marktplaats.Product{sample(item, 30000)}, manualTestConfig(), now)
	// And the product's Koopregels, which a yes is checked against too.
	view, err := st.BuyRules(ctx, watch, admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveBuyRules(ctx, watch, admin, askRules(), view.Revision); err != nil {
		t.Fatal(err)
	}
	id, _, err := st.StartNegotiation(ctx, store.NewNegotiation{Account: admin, WatchID: watch, ItemID: item, Title: "PS5", URL: "https://www.marktplaats.nl/v/" + item,
		PriceType: "FIXED", Rules: askRules()}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Only this one is due, so the claim takes it.
	execSQL(t, st, `UPDATE negotiations SET wake_at = CASE WHEN id = $1 THEN $2::timestamptz END WHERE finished_at IS NULL`, id, now)
	// Long enough to outlast a claim made in the past (the expired question).
	c, err := st.ClaimNegotiation(ctx, "agent", now, 3*time.Hour)
	if err != nil || c.ID != id {
		t.Fatalf("claim: %+v %v", c, err)
	}
	a, err := st.Ask(ctx, id, c.ClaimID, buyer.Question{Kind: buyer.AboutPrice, Note: "€270 bieden?", ExpiresAt: expires,
		Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 27000}}, SeenSeq: c.EventSeq}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseNegotiation(ctx, id, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	return id, a
}

func TestNegotiationRoutes(t *testing.T) {
	h, m, admin, cookie, user := adminApp(t)
	st := m.Store
	ctx := t.Context()
	watch, err := st.CreateWatch(ctx, st.Queries, manualTestConfig(), admin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, question := askIn(t, st, admin, watch, "m1", now, now.Add(time.Hour))

	// Admins only, each their own.
	if w, _ := as(h, sessionFor(t, st, user), "GET", "/api/negotiations", ""); w.Code != 403 {
		t.Fatalf("a normal account: %d %s", w.Code, w.Body)
	}
	other, err := st.CreateAccount("tweede@voorbeeld.nl", adminPassword, i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	buyerAdmin(t, st, other)
	otherCookie := sessionFor(t, st, other)
	if w, _ := as(h, otherCookie, "GET", "/api/negotiations/"+id, ""); w.Code != 404 || codeOf(w) != "buyer.not_found" {
		t.Fatalf("another admin's negotiation: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, otherCookie, "POST", "/api/negotiations/"+id+"/pause", "{}"); w.Code != 404 {
		t.Fatalf("pausing another admin's negotiation: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, otherCookie, "POST", "/api/approvals/"+question.ID+"/answer", `{"answer":"yes"}`); w.Code != 404 || codeOf(w) != "buyer.approval_not_found" {
		t.Fatalf("answering another admin's question: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, otherCookie, "GET", "/api/negotiations", ""); w.Code != 200 || w.Body.String() != "{\"items\":[],\"next\":\"\"}\n" {
		t.Fatalf("another admin's list: %d %s", w.Code, w.Body)
	}

	w, _ := as(h, cookie, "GET", "/api/negotiations", "")
	var list store.NegotiationList
	if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != 200 || err != nil || len(list.Items) != 1 || list.Items[0].Question == nil || list.Items[0].State != buyer.WaitingForYou {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	for path, code := range map[string]string{"/api/negotiations?view=all": "buyer.view", "/api/negotiations?before=x": "buyer.cursor"} {
		if w, _ := as(h, cookie, "GET", path, ""); w.Code != 400 || codeOf(w) != code {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w, _ := as(h, cookie, "GET", "/api/negotiations/nope", ""); w.Code != 404 {
		t.Fatalf("malformed ID: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "GET", "/api/negotiations/"+id, "")
	var detail store.NegotiationDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); w.Code != 200 || err != nil || len(detail.Events) < 4 || detail.Question == nil || detail.Question.ID != question.ID || len(detail.Rules) == 0 {
		t.Fatalf("detail: %d %s", w.Code, w.Body)
	}

	// Answering.
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+question.ID+"/answer", `{"answer":"maybe"}`); w.Code != 400 || codeOf(w) != "buyer.answer_invalid" {
		t.Fatalf("unknown answer: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+question.ID+"/answer", `{"answer":"write"}`); w.Code != 400 {
		t.Fatalf("write without words: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/approvals/nope/answer", `{"answer":"yes"}`); w.Code != 404 {
		t.Fatalf("malformed question ID: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "POST", "/api/approvals/"+question.ID+"/answer", `{"answer":"yes"}`)
	var answered store.Approval
	if err := json.Unmarshal(w.Body.Bytes(), &answered); w.Code != 200 || err != nil || answered.Status != "answered" || answered.Answer != "yes" || answered.AnsweredVia != "dashboard" {
		t.Fatalf("yes: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "POST", "/api/approvals/"+question.ID+"/answer", `{"answer":"no"}`)
	var refused struct {
		Code     string         `json:"code"`
		Approval store.Approval `json:"approval"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &refused); w.Code != 409 || err != nil || refused.Code != "buyer.approval_answered" || refused.Approval.Answer != "yes" {
		t.Fatalf("second answer: %d %s", w.Code, w.Body)
	}

	// Expired: 410. Overtaken by the seller: 409 with the newer question.
	_, expired := askIn(t, st, admin, watch, "m2", now.Add(-2*time.Hour), now.Add(-time.Hour))
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+expired.ID+"/answer", `{"answer":"yes"}`); w.Code != 410 || codeOf(w) != "buyer.approval_expired" {
		t.Fatalf("expired: %d %s", w.Code, w.Body)
	}
	third, overtaken := askIn(t, st, admin, watch, "m3", now, now.Add(time.Hour))
	if _, err := st.RecordIncoming(ctx, third, store.Incoming{Kind: buyer.SendMessage, Text: "Nog 1 andere gegadigde", ExternalID: "t-8"}, now); err != nil {
		t.Fatal(err)
	}
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+overtaken.ID+"/answer", `{"answer":"yes"}`); w.Code != 409 || codeOf(w) != "buyer.approval_superseded" {
		t.Fatalf("superseded: %d %s", w.Code, w.Body)
	}
	// Closed by the user's own pause.
	fourth, withdrawn := askIn(t, st, admin, watch, "m4", now, now.Add(time.Hour))
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+fourth+"/pause", "{}"); w.Code != 200 {
		t.Fatalf("pause: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+withdrawn.ID+"/answer", `{"answer":"yes"}`); w.Code != 409 || codeOf(w) != "buyer.approval_cancelled" {
		t.Fatalf("withdrawn: %d %s", w.Code, w.Body)
	}

	// Pause, resume, take over, hand back, cancel.
	steps := []struct {
		path  string
		check func(store.Negotiation) bool
	}{
		{"pause", func(n store.Negotiation) bool { return n.Paused }},
		{"resume", func(n store.Negotiation) bool { return !n.Paused }},
		{"take-over", func(n store.Negotiation) bool { return n.Driver == "user" }},
		{"hand-back", func(n store.Negotiation) bool { return n.Driver == "ai" }},
		{"cancel", func(n store.Negotiation) bool { return n.State == buyer.Cancelled && n.FinishedMS != nil }},
	}
	for _, step := range steps {
		w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/"+step.path, "{}")
		var n store.Negotiation
		if err := json.Unmarshal(w.Body.Bytes(), &n); w.Code != 200 || err != nil || n.ID != id || !step.check(n) {
			t.Fatalf("%s: %d %s", step.path, w.Code, w.Body)
		}
	}
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pause", "{}"); w.Code != 409 || codeOf(w) != "buyer.not_allowed" {
		t.Fatalf("pausing a cancelled negotiation: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pause", `{"x":1}`); w.Code != 400 {
		t.Fatalf("a body: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "GET", "/api/negotiations?view=finished", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != id {
		t.Fatalf("finished: %d %s", w.Code, w.Body)
	}
}

// An account that may not use the AI buyer (blocked or demoted in the
// meantime) gets 403.
func TestBuyerOffIsForbidden(t *testing.T) {
	w := httptest.NewRecorder()
	negotiationError(w, httptest.NewRequest("POST", "/api/approvals/x/answer", nil), store.ErrBuyerOff)
	if w.Code != 403 || codeOf(w) != "buyer.off" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// pickupIn starts a negotiation on item with a pickup planned at at.
func pickupIn(t *testing.T, st *store.Store, admin, watch, item string, now, at time.Time) string {
	t.Helper()
	id, _, err := st.StartNegotiation(t.Context(), store.NewNegotiation{Account: admin, WatchID: watch, ItemID: item, Title: "PS5", URL: "https://www.marktplaats.nl/v/" + item,
		PriceType: "FIXED", Rules: askRules()}, now)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, st, `UPDATE negotiations SET state = 'pickup_planned', agreed_cents = 25000, pickup_at = $2, pickup_place = 'Teststraat 1' WHERE id = $1`, id, at)
	return id
}

// The pickup routes act on the pickup the user saw, not on one moved since.
func TestPickupRoutes(t *testing.T) {
	h, m, admin, cookie, _ := adminApp(t)
	st := m.Store
	watch, err := st.CreateWatch(t.Context(), st.Queries, manualTestConfig(), admin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	at := now.Add(24 * time.Hour).Truncate(time.Millisecond)
	id := pickupIn(t, st, admin, watch, "m81", now, at)
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pickup/cant", "{}"); w.Code != 400 || codeOf(w) != "buyer.pickup_at" {
		t.Fatalf("without at_ms: %d %s", w.Code, w.Body)
	}
	old := fmt.Sprintf(`{"at_ms":%d}`, at.Add(-time.Hour).UnixMilli())
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pickup/cant", old); w.Code != 409 || codeOf(w) != "buyer.no_pickup" {
		t.Fatalf("an older pickup: %d %s", w.Code, w.Body)
	}
	// The dashboard goes by the time and the place (#144).
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pickup/done", fmt.Sprintf(`{"at_ms":%d}`, at.UnixMilli())); w.Code != 409 || codeOf(w) != "buyer.pickup_time" {
		t.Fatalf("Gelukt before the time: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pickup/cant", fmt.Sprintf(`{"at_ms":%d,"place":"Elders 1"}`, at.UnixMilli())); w.Code != 409 || codeOf(w) != "buyer.no_pickup" {
		t.Fatalf("Lukt niet for another place: %d %s", w.Code, w.Body)
	}
	at = now.Add(-time.Hour).Truncate(time.Millisecond)
	execSQL(t, st, `UPDATE negotiations SET pickup_at = $2 WHERE id = $1`, id, at)
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pickup/cant", fmt.Sprintf(`{"at_ms":%d}`, at.UnixMilli())); w.Code != 409 || codeOf(w) != "buyer.pickup_time" {
		t.Fatalf("Lukt niet after the time: %d %s", w.Code, w.Body)
	}
	w, _ := as(h, cookie, "POST", "/api/negotiations/"+id+"/pickup/done", fmt.Sprintf(`{"at_ms":%d,"place":"Teststraat 1"}`, at.UnixMilli()))
	var n store.Negotiation
	if err := json.Unmarshal(w.Body.Bytes(), &n); w.Code != 200 || err != nil || n.State != buyer.Done {
		t.Fatalf("done: %d %s", w.Code, w.Body)
	}
}

// The dashboard's own routes (#80): the waiting view, the user's message and
// bid, and the state of a negotiation the user took over.
func TestNegotiationUserRoutes(t *testing.T) {
	h, m, admin, cookie, _ := adminApp(t)
	st := m.Store
	watch, err := st.CreateWatch(t.Context(), st.Queries, manualTestConfig(), admin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, _ := askIn(t, st, admin, watch, "m1", now, now.Add(time.Hour))
	var list store.NegotiationList
	if w, _ := as(h, cookie, "GET", "/api/negotiations?view=waiting", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != id {
		t.Fatalf("waiting: %d %s", w.Code, w.Body)
	}
	base := "/api/negotiations/" + id
	msg := `{"text":"Morgen ophalen?","key":"00000000-0000-4000-8000-000000000001"}`
	if w, _ := as(h, cookie, "POST", base+"/messages", msg); w.Code != 409 || codeOf(w) != "buyer.not_yours" {
		t.Fatalf("while the AI drives: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", base+"/take-over", "{}"); w.Code != 200 {
		t.Fatalf("take over: %d %s", w.Code, w.Body)
	}
	for path, body := range map[string]string{
		base + "/messages": msg,
		base + "/bids":     `{"amount_cents":26500,"key":"00000000-0000-4000-8000-000000000002"}`,
	} {
		if w, _ := as(h, cookie, "POST", path, body); w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w, _ := as(h, cookie, "POST", base+"/bids", `{"amount_cents":0,"key":"00000000-0000-4000-8000-000000000003"}`); w.Code != 400 || codeOf(w) != "buyer.send_invalid" {
		t.Fatalf("a bid of nothing: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", base+"/state", `{"state":"stopped"}`); w.Code != 400 || codeOf(w) != "buyer.state_invalid" {
		t.Fatalf("stopped: %d %s", w.Code, w.Body)
	}
	var n store.Negotiation
	if w, _ := as(h, cookie, "POST", base+"/state", `{"state":"agreed","agreed_cents":26500}`); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &n) != nil || n.State != buyer.Agreed || n.AgreedCents == nil || *n.AgreedCents != 26500 {
		t.Fatalf("agreed: %d %s", w.Code, w.Body)
	}
	var detail store.NegotiationDetail
	if w, _ := as(h, cookie, "GET", base, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Actions) < 2 {
		t.Fatalf("detail: %d %s", w.Code, w.Body)
	}

	// Pauzeer on a question pauses only while that question still asks.
	_, answered := askIn(t, st, admin, watch, "m2", now, now.Add(time.Hour))
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+answered.ID+"/answer", `{"answer":"no"}`); w.Code != 200 {
		t.Fatalf("no: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/approvals/"+answered.ID+"/pause", "{}"); w.Code != 409 || codeOf(w) != "buyer.approval_answered" {
		t.Fatalf("pausing an answered question: %d %s", w.Code, w.Body)
	}
	_, open := askIn(t, st, admin, watch, "m3", now, now.Add(time.Hour))
	for range 2 {
		if w, _ := as(h, cookie, "POST", "/api/approvals/"+open.ID+"/pause", "{}"); w.Code != 200 {
			t.Fatalf("pausing a question: %d %s", w.Code, w.Body)
		}
	}
}

// The dashboard's Ophalen card (#144): view=pickups lists the open ones with
// a planned pickup, the first first, also while a question waits; none
// without, no dry run, none after Lukt niet or Niet gelukt. Niet gelukt
// answers the pickup: no answer counts after it, until a new one is planned.
func TestPickupsView(t *testing.T) {
	h, m, admin, cookie, _ := adminApp(t)
	st := m.Store
	watch, err := st.CreateWatch(t.Context(), st.Queries, manualTestConfig(), admin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	at := now.Add(24 * time.Hour).Truncate(time.Millisecond)
	past := now.Add(-time.Hour).Truncate(time.Millisecond)
	planned := pickupIn(t, st, admin, watch, "m1", now, at)
	asking := pickupIn(t, st, admin, watch, "m2", now, past)
	execSQL(t, st, `UPDATE negotiations SET state = 'waiting_for_you', resume_state = 'pickup_planned' WHERE id = $1`, asking)
	askIn(t, st, admin, watch, "m3", now, now.Add(time.Hour))
	dry := pickupIn(t, st, admin, watch, "m4", now, at)
	execSQL(t, st, `UPDATE negotiations SET dry_run = true WHERE id = $1`, dry)
	ids := func() []string {
		var list store.NegotiationList
		w, _ := as(h, cookie, "GET", "/api/negotiations?view=pickups", "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("pickups: %d %s", w.Code, w.Body)
		}
		var out []string
		for _, n := range list.Items {
			if n.Pickup == nil || n.Pickup.Failed {
				t.Fatalf("pickup of %s: %+v", n.ID, n.Pickup)
			}
			out = append(out, n.ID)
		}
		return out
	}
	if got := ids(); !slices.Equal(got, []string{asking, planned}) {
		t.Fatalf("pickups %v, want the first first: %v", got, []string{asking, planned})
	}
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+planned+"/pickup/cant", fmt.Sprintf(`{"at_ms":%d}`, at.UnixMilli())); w.Code != 200 {
		t.Fatalf("cant: %d %s", w.Code, w.Body)
	}
	if got := ids(); !slices.Equal(got, []string{asking}) {
		t.Fatalf("after Lukt niet: %v", got)
	}
	failed := fmt.Sprintf(`{"at_ms":%d}`, past.UnixMilli())
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+asking+"/pickup/failed", failed); w.Code != 200 {
		t.Fatalf("failed: %d %s", w.Code, w.Body)
	}
	if got := ids(); len(got) != 0 {
		t.Fatalf("after Niet gelukt: %v", got)
	}
	var detail store.NegotiationDetail
	if w, _ := as(h, cookie, "GET", "/api/negotiations/"+asking, ""); json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Pickup == nil || !detail.Pickup.Failed {
		t.Fatalf("detail after Niet gelukt: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"failed", "done"} {
		if w, _ := as(h, cookie, "POST", "/api/negotiations/"+asking+"/pickup/"+path, failed); w.Code != 409 || codeOf(w) != "buyer.no_pickup" {
			t.Fatalf("%s after Niet gelukt: %d %s", path, w.Code, w.Body)
		}
	}
	// The agent plans it again: a new pickup, which can be answered again.
	execSQL(t, st, `INSERT INTO negotiation_events (negotiation_id, seq, at, kind, actor, body, reason)
		SELECT id, event_seq + 1, now(), 'pickup', 'ai', '', '' FROM negotiations WHERE id = $1`, asking)
	execSQL(t, st, `UPDATE negotiations SET event_seq = event_seq + 1, paused_at = NULL, state = 'pickup_planned', resume_state = NULL WHERE id = $1`, asking)
	if got := ids(); !slices.Equal(got, []string{asking}) {
		t.Fatalf("planned again: %v", got)
	}
	if w, _ := as(h, cookie, "POST", "/api/negotiations/"+asking+"/pickup/done", failed); w.Code != 200 {
		t.Fatalf("done after planning again: %d %s", w.Code, w.Body)
	}
}
