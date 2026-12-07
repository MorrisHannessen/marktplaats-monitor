package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
)

// The JSON of the defaults is part of the snapshot contract (buy_rules.go):
// a change here is a new version.
const (
	defaultBuyRulesJSON = `{"version":1,"mode":"off","price":{"opening":"good_deal","opening_percent":80,"max_cents":null,"step_cents":500},` +
		`"bid_listings":{"allowed":false,"max_cents":null},"pickup":{"allowed":false,"max_km":25},` +
		`"shipping":{"allowed":false,"max_cost_cents":1000,"only_with_buyer_protection":true},"pay_without_yes":false,` +
		`"scam":{"stop_from":"possible","stop_percent":null},"negotiations":{"max_open":1,"stop_others_on_deal":true},"tone":""}`
	defaultBuyerAccountJSON = `{"version":1,"first_name":"","pickup_times":[],"spend_cap_day_cents":null,"spend_cap_week_cents":null}`
)

func TestBuyRulesDefaultsJSON(t *testing.T) {
	for _, c := range []struct {
		value any
		want  string
	}{{DefaultBuyRules(), defaultBuyRulesJSON}, {DefaultBuyerAccount(), defaultBuyerAccountJSON}} {
		got, err := json.Marshal(c.value)
		if err != nil || string(got) != c.want {
			t.Errorf("defaults are\n%s\nwant\n%s (%v)", got, c.want, err)
		}
	}
	if DefaultBuyRules().Validate() != nil || DefaultBuyerAccount().Validate() != nil || DefaultBuyRules().On() {
		t.Fatal("the defaults must be valid and off")
	}
}

// readsBack checks that a full example of a version reads and marshals back
// byte for byte (line endings aside: Git may check it out with CRLF).
func readsBack[T any](t *testing.T, path string, read func([]byte) (T, error)) T {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	value, err := read(raw)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	again, _ := json.MarshalIndent(value, "", "  ")
	if string(append(again, '\n')) != string(raw) {
		t.Fatalf("%s reads back as\n%s", path, again)
	}
	return value
}

func TestBuyRulesV1Example(t *testing.T) {
	r := readsBack(t, "testdata/buy_rules_v1.json", ReadBuyRules)
	if r.Mode != BuyModeAuto || *r.Price.MaxCents != 32500 || !r.PayWithoutYes || *r.Scam.StopPercent != 45 || r.Shipping.OnlyWithBuyerProtection {
		t.Fatalf("read: %+v", r)
	}
	a := readsBack(t, "testdata/buyer_account_v1.json", ReadBuyerAccount)
	if len(a.PickupTimes) != 2 || !a.HasSpendCap() || a.FirstName != "Sanne" {
		t.Fatalf("read: %+v", a)
	}
}

func TestDecodeBuyRules(t *testing.T) {
	r, err := DecodeBuyRules([]byte(`{"mode": "auto", "price": {"max_cents": 30000}, "pickup": {"allowed": true}, "tone": "  kort  "}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != BuyModeAuto || *r.Price.MaxCents != 30000 || r.Price.StepCents != 500 || r.Pickup.MaxKm != 25 || r.Tone != "kort" || r.Version != 1 {
		t.Fatalf("decoded: %+v", r)
	}
	if _, err := DecodeBuyRules([]byte(`{"version": 1, "scam": {"stop_from": "percent", "stop_percent": 50}}`)); err != nil {
		t.Fatal(err)
	}
	// A percent the page kept from before is dropped outside "percent".
	if r, err := DecodeBuyRules([]byte(`{"scam": {"stop_from": "likely", "stop_percent": 50}}`)); err != nil || r.Scam.StopPercent != nil {
		t.Fatalf("decoded %+v, %v", r.Scam, err)
	}
	for _, body := range []string{
		`null`, `[]`, `{"mode": "maybe"}`, `{"unknown": 1}`, `{"price": {"unknown": 1}}`, `{"version": 2}`, `{"version": 0}`, `{} {}`,
		`{"price": {"opening": "cheap"}}`, `{"price": {"opening_percent": 20}}`, `{"price": {"max_cents": 0}}`,
		`{"price": {"max_cents": 10000001}}`, `{"price": {"step_cents": 50}}`,
		`{"price": {"max_cents": 1000}, "bid_listings": {"max_cents": 2000}}`, `{"bid_listings": {"max_cents": -1}}`,
		`{"pickup": {"max_km": 0}}`, `{"pickup": {"max_km": 301}}`, `{"shipping": {"max_cost_cents": 100001}}`,
		`{"shipping": {"max_cost_cents": -1}}`, `{"pay_without_yes": true}`,
		`{"scam": {"stop_from": "never"}}`, `{"scam": {"stop_from": "percent"}}`, `{"scam": {"stop_from": "percent", "stop_percent": 0}}`,
		`{"negotiations": {"max_open": 0}}`, `{"negotiations": {"max_open": 11}}`,
		`{"mode": "auto", "pickup": {"allowed": true}}`, `{"mode": "auto", "price": {"max_cents": 1000}}`,
		`{"tone": "kort\u0000"}`, `{"tone": "kort\nvriendelijk"}`, `{"tone": "` + string(bytes.Repeat([]byte("a"), 201)) + `"}`,
		`{"price": {"max_cents": 12.5}}`, `{"MODE": "ask"}`, `{"price": {"Max_Cents": 1000}}`, `{"mode": "ask", "mode": "off"}`,
		`{"tone": "kort\u2028vriendelijk"}`, `{"tone": "\u202ekort"}`, `{"tone": "kort\u200b"}`,
	} {
		if _, err := DecodeBuyRules([]byte(body)); err == nil {
			t.Errorf("%s was accepted", body)
		} else if _, ok := errors.AsType[*i18n.Error](err); !ok {
			t.Errorf("%s: %v has no text for the page", body, err)
		}
	}
}

func TestReadBuyRules(t *testing.T) {
	// A product never saved holds only this; it reads as the defaults.
	r, err := ReadBuyRules([]byte(`{"version": 1, "mode": "off"}`))
	if err != nil || r != DefaultBuyRules() {
		t.Fatalf("read %+v, %v", r, err)
	}
	for body, want := range map[string]error{
		`{"mode": "auto"}`:                      ErrBuyRulesNoVersion,
		`{"version": 2, "mode": "auto"}`:        ErrBuyRulesNewer,
		`{"version": 1, "only_weekdays": true}`: ErrBuyRulesInvalid, // an unknown field at a known version
		`{"version": 1, "mode": "auto"}`:        ErrBuyRulesInvalid, // fails validation: no max price
		`{"version": 0}`:                        ErrBuyRulesInvalid,
		`null`:                                  ErrBuyRulesInvalid,
		`[1]`:                                   ErrBuyRulesInvalid,
		// encoding/json would take these: other letter case, a field twice.
		`{"version": 1, "MODE": "ask"}`:                                         ErrBuyRulesInvalid,
		`{"version": 1, "mode": "ask", "Pay_Without_Yes": true}`:                ErrBuyRulesInvalid,
		`{"version": 1, "price": {"MAX_CENTS": 1000}}`:                          ErrBuyRulesInvalid,
		`{"version": 1, "mode": "ask", "mode": "off"}`:                          ErrBuyRulesInvalid,
		`{"version": 1, "scam": {"stop_from": "possible", "stop_percent": 40}}`: ErrBuyRulesInvalid,
	} {
		r, err := ReadBuyRules([]byte(body))
		if !errors.Is(err, want) || r.On() {
			t.Errorf("%s: read %+v, %v; want %v and off", body, r, err, want)
		}
	}
	// What a build marshals, it reads back the same.
	in := DefaultBuyRules()
	in.Mode, in.Price.MaxCents, in.Shipping.Allowed, in.PayWithoutYes = BuyModeAuto, ptr(int64(20000)), true, true
	b, _ := json.Marshal(in)
	if out, err := ReadBuyRules(b); err != nil || out.Mode != in.Mode || *out.Price.MaxCents != 20000 || !out.PayWithoutYes {
		t.Fatalf("round trip: %+v, %v", out, err)
	}
}

func TestBuyerAccount(t *testing.T) {
	a, err := DecodeBuyerAccount([]byte(`{"first_name": " Sanne ", "spend_cap_week_cents": 50000, "pickup_times": [{"day": "mon", "from": "09:00", "to": "12:00"}]}`))
	if err != nil || a.FirstName != "Sanne" || !a.HasSpendCap() || len(a.PickupTimes) != 1 {
		t.Fatalf("decoded %+v, %v", a, err)
	}
	if a, err := DecodeBuyerAccount([]byte(`{"pickup_times": null}`)); err != nil || a.PickupTimes == nil || a.HasSpendCap() {
		t.Fatalf("decoded %+v, %v", a, err)
	}
	for _, body := range []string{
		`null`, `{"unknown": 1}`, `{"version": 2}`, `{"first_name": "Sa\u0000nne"}`, `{"first_name": "` + string(bytes.Repeat([]byte("a"), 41)) + `"}`,
		`{"spend_cap_day_cents": 0}`, `{"spend_cap_day_cents": 10000001}`, `{"spend_cap_day_cents": 5000, "spend_cap_week_cents": 4000}`,
		`{"pickup_times": [{"day": "monday", "from": "09:00", "to": "12:00"}]}`, `{"pickup_times": [{"day": "mon", "from": "9:00", "to": "12:00"}]}`,
		`{"pickup_times": [{"day": "mon", "from": "12:00", "to": "12:00"}]}`, `{"pickup_times": [{"day": "mon", "from": "24:00", "to": "25:00"}]}`,
		`{"pickup_times": [{"day": "mon", "from": "09:00\u0000", "to": "12:00"}]}`, `{"pickup_times": [{"day": "mon", "extra": 1}]}`,
		`{"pickup_times": [{"DAY": "mon", "from": "09:00", "to": "12:00"}]}`, `{"first_name": "Sanne", "first_name": "Piet"}`,
		`{"first_name": "\u202eSanne"}`,
		`{"pickup_times": [` + string(bytes.Repeat([]byte(`{"day": "mon", "from": "09:00", "to": "12:00"},`), 22)) + `{"day": "mon", "from": "09:00", "to": "12:00"}]}`,
	} {
		if _, err := DecodeBuyerAccount([]byte(body)); err == nil {
			t.Errorf("%s was accepted", body)
		} else if _, ok := errors.AsType[*i18n.Error](err); !ok {
			t.Errorf("%s: %v has no text for the page", body, err)
		}
	}
	for body, want := range map[string]error{
		`{}`:                         ErrBuyRulesNoVersion,
		`{"version": 2}`:             ErrBuyRulesNewer,
		`{"version": 1, "extra": 1}`: ErrBuyRulesInvalid,
		`{"version": 1, "Spend_Cap_Day_Cents": 100}`: ErrBuyRulesInvalid,
		`{"version": 1, "first_name": "\n"}`:         ErrBuyRulesInvalid,
	} {
		if a, err := ReadBuyerAccount([]byte(body)); !errors.Is(err, want) || a.HasSpendCap() {
			t.Errorf("%s: read %+v, %v; want %v", body, a, err, want)
		}
	}
}

func TestReadBuyerAccountWithoutPickupTimes(t *testing.T) {
	a, err := ReadBuyerAccount([]byte(`{"version": 1, "pickup_times": null}`))
	if err != nil || a.PickupTimes == nil {
		t.Fatalf("read %+v, %v", a, err)
	}
	if b, _ := json.Marshal(a); string(b) != defaultBuyerAccountJSON {
		t.Fatalf("marshals as %s", b)
	}
}

// Rules that are on name every limit: one that is missing or null reads as
// off, never as this build's default (free shipping must not become €10).
func TestReadBuyRulesNeedsEveryLimitWhenOn(t *testing.T) {
	raw, err := os.ReadFile("testdata/buy_rules_v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var full map[string]any
	if err := json.Unmarshal(raw, &full); err != nil {
		t.Fatal(err)
	}
	read := func(change func(m map[string]any)) error {
		m := map[string]any{}
		b, _ := json.Marshal(full)
		_ = json.Unmarshal(b, &m)
		change(m)
		b, _ = json.Marshal(m)
		_, err := ReadBuyRules(b)
		return err
	}
	if err := read(func(map[string]any) {}); err != nil {
		t.Fatalf("the full example: %v", err)
	}
	shipping := func(m map[string]any) map[string]any { return m["shipping"].(map[string]any) }
	for name, change := range map[string]func(m map[string]any){
		"shipping cost missing":  func(m map[string]any) { delete(shipping(m), "max_cost_cents") },
		"shipping cost null":     func(m map[string]any) { shipping(m)["max_cost_cents"] = nil },
		"pickup missing":         func(m map[string]any) { delete(m, "pickup") },
		"pickup null":            func(m map[string]any) { m["pickup"] = nil },
		"tone missing":           func(m map[string]any) { delete(m, "tone") },
		"step null":              func(m map[string]any) { m["price"].(map[string]any)["step_cents"] = nil },
		"ask with a field gone":  func(m map[string]any) { m["mode"] = "ask"; delete(m, "negotiations") },
		"pay flag missing":       func(m map[string]any) { delete(m, "pay_without_yes") },
		"scam stop from missing": func(m map[string]any) { delete(m["scam"].(map[string]any), "stop_from") },
	} {
		if err := read(change); !errors.Is(err, ErrBuyRulesInvalid) {
			t.Errorf("%s: %v, want invalid (off)", name, err)
		}
	}
	// A null where the schema has one is fine: no max for bid listings.
	if err := read(func(m map[string]any) { m["bid_listings"].(map[string]any)["max_cents"] = nil }); err != nil {
		t.Errorf("bid listings without a max: %v", err)
	}
	// Rules that are off may be partial: they allow nothing.
	if r, err := ReadBuyRules([]byte(`{"version": 1, "mode": "off", "pay_without_yes": false}`)); err != nil || r.On() {
		t.Errorf("off and partial: %+v, %v", r, err)
	}
}

func TestBuyRulesText(t *testing.T) {
	for _, body := range []string{`{"tone": "\tkort"}`, `{"tone": "kort\n"}`, `{"version": null}`, `{"price": null}`, `{"price": {"step_cents": null}}`} {
		if _, err := DecodeBuyRules([]byte(body)); err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
	// Emoji and names that need a zero-width joiner or non-joiner are fine.
	for _, tone := range []string{"kort 👩\u200d💻", "می\u200cخواهم"} {
		b, _ := json.Marshal(map[string]string{"tone": tone})
		if r, err := DecodeBuyRules(b); err != nil || r.Tone != tone {
			t.Errorf("%q: %+v, %v", tone, r.Tone, err)
		}
	}
	if a, err := DecodeBuyerAccount([]byte(`{"first_name": "  Sanne  "}`)); err != nil || a.FirstName != "Sanne" {
		t.Errorf("spaces around a name: %q, %v", a.FirstName, err)
	}
	if _, err := DecodeBuyerAccount([]byte(`{"first_name": "Sanne\t"}`)); err == nil {
		t.Error("a tab after a name was accepted")
	}
	// A text without values still shows a percent sign as one.
	for key, want := range map[string]string{"buy.opening_percent": "30–100% of", "rules.good_deal": "1–60% under"} {
		if got := i18n.E(key).Text(i18n.EN); !strings.Contains(got, want) || strings.Contains(got, "%%") {
			t.Errorf("%s: %q", key, got)
		}
	}
}

// The account's own phone number and address (#151): optional, tidied, and
// what the guard looks for.
func TestBuyerAccountOwnDetails(t *testing.T) {
	a, err := DecodeBuyerAccount([]byte(`{"version": 1, "phone": " +31 6-1234 5678 ", "street": " Dam   12 ", "postcode": "1012js"}`))
	if err != nil || a.Phone != "+31 6-1234 5678" || a.Street != "Dam 12" || a.Postcode != "1012 JS" {
		t.Fatalf("decoded %+v, %v", a, err)
	}
	if got := a.Own(); !slices.Equal(got, []string{"612345678", "Dam 12", "1012 JS"}) {
		t.Fatalf("own %v", got)
	}
	for _, phone := range []string{"0612345678", "+31 6 12345678", "0031 6-12345678", "020 123 4567"} {
		if _, err := DecodeBuyerAccount([]byte(`{"version": 1, "phone": "` + phone + `"}`)); err != nil {
			t.Errorf("%s: %v", phone, err)
		}
	}
	stored, own := a.Split()
	if stored.Phone != "" || stored.Street != "" || stored.Postcode != "" || own.Street != "Dam 12" {
		t.Fatalf("split %+v %+v", stored, own)
	}
	if back, err := stored.WithOwn(own); err != nil || back.Phone != a.Phone || back.Street != a.Street || back.Postcode != a.Postcode || back.FirstName != a.FirstName {
		t.Fatalf("with own %+v, %v", back, err)
	}
	if got := DefaultBuyerAccount().Own(); len(got) != 0 {
		t.Fatalf("own without details %v", got)
	}
	if b, _ := json.Marshal(DefaultBuyerAccount()); string(b) != defaultBuyerAccountJSON {
		t.Fatalf("empty details are left out: %s", b)
	}
	for _, body := range []string{
		`{"version": 1, "phone": "12345"}`, `{"version": 1, "phone": "06 1234 567a"}`, `{"version": 1, "phone": "+31 6 1234 5678 9012 3456"}`,
		`{"version": 1, "phone": "+44 7911 123456"}`, `{"version": 1, "phone": "0031 6 1234 567"}`, `{"version": 1, "phone": "31612345678"}`, `{"version": 1, "street": "A 1"}`,
		`{"version": 1, "street": "Dam"}`, `{"version": 1, "street": "12"}`, `{"version": 1, "street": "Dam 12\u202e"}`,
		`{"version": 1, "street": "Dam 12 ` + string(bytes.Repeat([]byte("a"), 80)) + `"}`,
		`{"version": 1, "postcode": "0123 AB"}`, `{"version": 1, "postcode": "1012"}`, `{"version": 1, "postcode": "1012 J5"}`,
	} {
		if _, err := DecodeBuyerAccount([]byte(body)); err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
}
