package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fixture is one recorded, documented or made-up exchange in testdata.
type fixture struct {
	Source   string `json:"source"`
	Recorded string `json:"recorded"`
	Request  struct {
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	} `json:"request"`
	Response struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	} `json:"response"`
	Varies  []string `json:"varies"`
	Assumed []string `json:"assumed"`
	Notes   string   `json:"notes"`
}

type flows struct {
	Notes string `json:"notes"`
	Flows []struct {
		Name  string   `json:"name"`
		Steps []string `json:"steps"`
	} `json:"flows"`
}

// leaks are patterns that must never be in testdata: personal data and
// secrets that a redaction missed.
var leaks = []struct {
	what string
	re   *regexp.Regexp
}{
	{"email address", regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)},
	{"phone number", regexp.MustCompile(`(?:\+31|0031|\b0)[\s-]?[1-9](?:[\s-]?\d){7,8}\b`)},
	{"postcode", regexp.MustCompile(`\b[1-9]\d{3} ?[A-Za-z]{2}\b`)},
	{"IBAN", regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]){11,30}\b`)},
	{"JWT", regexp.MustCompile(`eyJ[A-Za-z0-9_-]{5,}`)},
	{"number of 7 or more digits", regexp.MustCompile(`\d{7,}`)},
	{"listing ID", regexp.MustCompile(`\b[ma]\d{9,}\b`)},
	{"HTML character reference", regexp.MustCompile(`&#x?[0-9A-Fa-f]+;`)},
}

// tokenRun finds runs that may be a token, hash, ID or base64. A run is a leak
// when it mixes upper case, lower case and digits, or holds 4 or more digits
// next to letters. Paths such as /identity/v2/login have too few digits.
var (
	tokenRun = regexp.MustCompile(`[A-Za-z0-9_\-+=/.]{16,}`)
	digit    = regexp.MustCompile(`\d`)
	upper    = regexp.MustCompile(`[A-Z]`)
	lower    = regexp.MustCompile(`[a-z]`)
)

func tokenLike(s string) bool {
	if !upper.MatchString(s) && !lower.MatchString(s) {
		return false
	}
	digits := len(digit.FindAllString(s, -1))
	return digits >= 4 || (digits > 0 && upper.MatchString(s) && lower.MatchString(s))
}

// placeholder matches the stand-ins of testdata/README.md, such as <USER_ID>
// and <COOKIE:aws-waf-token>.
var placeholder = regexp.MustCompile(`<[A-Z][A-Z0-9_]*(?::[A-Za-z0-9_.-]+)?>`)

// placeholders are the only stand-ins allowed. A cookie placeholder names the
// cookie, so a short real value can't hide behind <COOKIE:…>.
var placeholders = map[string]bool{
	"<COOKIE:session>": true, "<COOKIE:aws-waf-token>": true,
	"<XSRF_TOKEN>": true, "<TOKEN>": true, "<HASH>": true, "<TIMESTAMP>": true,
	"<USER_ID>": true, "<ENCRYPTED_USER_ID>": true, "<OTHER_USER_ID>": true, "<SELLER_ID>": true, "<LISTING_ID>": true,
	"<CONVERSATION_ID>": true, "<MESSAGE_ID>": true, "<BID_ID>": true, "<OTHER_BID_ID>": true, "<PAYMENT_REQUEST_ID>": true,
	"<VERIFICATION_ID>": true, "<ADDRESS_ID>": true,
	"<EMAIL>": true, "<PASSWORD>": true, "<NAME>": true, "<PHONE>": true, "<TEXT>": true, "<TITLE>": true,
	"<PAYMENT_PROVIDER>": true, "<BANK_BIC>": true, "<SHIPPING_OPTION>": true, "<THREATMETRIX_DOMAIN>": true, "<HTML>": true,
}

// scan returns what in a text looks like personal data or a secret, by kind
// and byte offset. It never returns the match itself, so a leak doesn't end up
// in test logs.
func scan(raw string) []string {
	var found []string
	at := func(what string, loc []int) {
		found = append(found, fmt.Sprintf("%s at byte %d", what, loc[0]))
	}
	for _, l := range leaks {
		for _, loc := range l.re.FindAllStringIndex(raw, -1) {
			at(l.what, loc)
		}
	}
	for _, loc := range tokenRun.FindAllStringIndex(raw, -1) {
		if tokenLike(raw[loc[0]:loc[1]]) {
			at("token-like string", loc)
		}
	}
	for _, loc := range placeholder.FindAllStringIndex(raw, -1) {
		if !placeholders[raw[loc[0]:loc[1]]] {
			at("unknown placeholder", loc)
		}
	}
	return found
}

// personalKey names a JSON field whose value is personal or secret, so it may
// only hold a placeholder, an empty value, a bool, or -1 (the system sender).
// A camel-case "Id" is matched by case, so currentMinimumBid is not an ID; an
// all-lower "…id" is matched only after a known noun.
var personalKey = regexp.MustCompile(`(^id$|^ids$|Id$|Ids$|ID$|(?i:_ids?$|(user|conversation|message|listing|item|ad|seller|buyer|bid|payment|account|sender|receiver|address)ids?$` +
	`|name$|nickname|email|phone|text|message|title|content|description|address|street|city|postcode|zip|iban|bsn` +
	`|token|hash|signature|uuid|session|password|secret|key$|csrf|xsrf|otp|smscode|verificationcode|link$|url$` +
	`|location|lat$|lon$|lng$|latitude|longitude))`)

// countKey names a personal-looking field that holds a count, such as
// unreadMessagesCount. Only there may a number be more than -1.
var countKey = regexp.MustCompile(`(?i)count$`)

// publicValues are the only literal values allowed under a personal key, by
// path (with [] for any array index): bank names and codes, the threatMetrix
// page number, the pay link's shape, and Marktplaats' fixed error texts.
var publicValues = map[string][]string{
	"response.body.result.data.paymentMethods[].name":           {"iDEAL"},
	"response.body.result.data.paymentMethods[].issuers[].id":   {"ABNANL2A", "INGBNL2A", "KNABNL2H", "RABONL2U", "SNSBNL2A"},
	"response.body.result.data.paymentMethods[].issuers[].name": {"ABN AMRO", "ING", "Knab", "Rabobank", "SNS"},
	"request.body.threatMetrix.pageID":                          {"14"},
	"response.body.paymentLink":                                 {"https://<PAYMENT_PROVIDER>/<TOKEN>"},
	"response.body.details.message":                             {"A bearer token is required via the Authorization header"},
	"response.body.message": {"A bearer token is required via the Authorization header",
		"WRONG_USERNAME_PASSWORD", "TWO_FACTOR_AUTH_NEEDED", "VERIFICATION_REQUESTS_BLOCKED", "USER_BLOCKED", "RUDE_LANGUAGE"},
}

func publicValue(path string, v any) bool {
	for _, ok := range publicValues[path] {
		if fmt.Sprint(v) == ok {
			return true
		}
	}
	return false
}

// checkValues returns the paths of personal fields in v that hold a
// real-looking value.
func checkValues(v any, path string) []string {
	var found []string
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			p := path + "." + k
			if personalKey.MatchString(k) {
				found = append(found, checkPersonal(k, x, p)...)
				continue
			}
			found = append(found, checkValues(x, p)...)
		}
	case []any:
		for _, x := range v {
			found = append(found, checkValues(x, path+"[]")...)
		}
	}
	return found
}

// checkPersonal checks the value of a personal key. An array is checked
// element by element against that key.
func checkPersonal(key string, v any, path string) []string {
	switch v := v.(type) {
	case map[string]any:
		return checkValues(v, path)
	case []any:
		var found []string
		for _, x := range v {
			found = append(found, checkPersonal(key, x, path+"[]")...)
		}
		return found
	}
	if publicValue(path, v) || safeValue(key, v) {
		return nil
	}
	return []string{path}
}

// safeValue reports whether a scalar under a personal key reveals nothing.
func safeValue(key string, v any) bool {
	switch v := v.(type) {
	case nil, bool:
		return true
	case float64:
		return v == -1 || countKey.MatchString(key)
	case string:
		return v == "" || placeholders[v]
	}
	return false
}

// literalSegment is a URL path segment that names an endpoint. Any other
// segment, such as an ID, must be a placeholder.
var literalSegment = regexp.MustCompile(`^(?:v\d+|p2p-payment|[A-Za-z][A-Za-z.\-]*)$`)

// checkURL returns what in a request URL or a location header may be a real
// value: a path segment that isn't a name or a placeholder, a query value that
// isn't a placeholder or a path, and personal fields in a tRPC input. It names
// the place, not the value.
func checkURL(raw, where string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		return []string{where + ": does not parse"}
	}
	var found []string
	checkPath := func(p, at string) {
		for i, seg := range strings.Split(p, "/") {
			if seg != "" && !placeholders[seg] && !literalSegment.MatchString(seg) {
				found = append(found, fmt.Sprintf("%s: path segment %d", at, i))
			}
		}
	}
	checkPath(u.Path, where)
	for k, vs := range u.Query() {
		for _, v := range vs {
			switch {
			case k == "input":
				var in any
				if err := json.Unmarshal([]byte(v), &in); err != nil {
					found = append(found, where+": input is not JSON")
					continue
				}
				found = append(found, checkValues(in, where+".input")...)
			case strings.HasPrefix(v, "/"):
				checkPath(v, where+": query "+k)
			case !placeholders[v]:
				found = append(found, where+": query "+k)
			}
		}
	}
	return found
}

// plainHeaders may hold literal values; every other header holds placeholders
// only.
var plainHeaders = map[string]bool{
	"content-type": true, "accept": true, "vary": true, "cache-control": true, "x-cache": true,
	"location": true, "retry-after": true, "x-amzn-waf-action": true,
}

var placeholderList = regexp.MustCompile(`^<[A-Z][A-Z0-9_]*(?::[A-Za-z0-9_.-]+)?>(?:; <[A-Z][A-Z0-9_]*(?::[A-Za-z0-9_.-]+)?>)*$`)

func checkHeaders(headers map[string]string) []string {
	var found []string
	for k, v := range headers {
		if k != strings.ToLower(k) {
			found = append(found, "header not lower case: "+k)
		}
		if plainHeaders[strings.ToLower(k)] {
			continue
		}
		if !placeholderList.MatchString(v) {
			found = append(found, "header holds a value, not placeholders: "+k)
			continue
		}
		for _, p := range strings.Split(v, "; ") {
			if !placeholders[p] {
				found = append(found, "header holds an unknown placeholder: "+k)
			}
		}
	}
	return found
}

func TestScanFindsLeaks(t *testing.T) {
	for _, bad := range []string{
		`{"email":"jan.jansen@example.nl"}`,
		`{"phone":"06-12345678"}`,
		`{"phone":"+31612345678"}`,
		`{"zip":"1012 AB"}`,
		`{"zip":"1012ab"}`,
		`{"iban":"NL91ABNA0417164300"}`,
		`{"iban":"DE89370400440532013000"}`,
		`{"notes":"NL91 ABNA 0417 1643 00"}`,
		`{"token":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.x"}`,
		`{"userId":1360823}`,
		`{"id":"user_13608231"}`,
		`{"url":"/v/api/bids/m2465180212"}`,
		`{"session":"a8f3b2c19d7e4f60a1b2c3d4e5f60718"}`,
		`{"csrf":"a8f3b2c19d7e4f60"}`,
		`{"b64":"am9obkBleGFtcGxlLm5s"}`,
		`{"run":"ab12cd34/ef56gh78+ij90kl12/mn34op56qr"}`,
		`{"html":"&#106;an&#64;example.nl"}`,
		`{"id":"<USERID>"}`,
		`{"cookie":"<COOKIE:x9k2>"}`,
	} {
		if len(scan(bad)) == 0 {
			t.Errorf("scan(%s) found nothing", bad)
		}
	}
	for _, good := range []string{
		`{"email":"<EMAIL>","id":"<USER_ID>","cookie":"<COOKIE:aws-waf-token>"}`,
		`{"maxPaymentAmount":250000,"recorded":"2026-11-18T12:00:00Z"}`,
		`{"url":"/messages/api/rpc/payments.getPaymentEscrowProperties"}`,
		`{"url":"/identity/v2/two-factor-auth-setup/challenge?key=<VERIFICATION_ID>"}`,
		`{"url":"/messages/api/p2p-payment/payment-requests/<PAYMENT_REQUEST_ID>/create-payment"}`,
		`{"code":"TWO_FACTOR_AUTH_SETUP_REQUIRED","issuer":"KNABNL2H"}`,
	} {
		if found := scan(good); len(found) != 0 {
			t.Errorf("scan(%s) = %v, want nothing", good, found)
		}
	}
}

// A leak found in testdata must not be printed again in the test log.
func TestScanDoesNotRepeatTheMatch(t *testing.T) {
	for secret, text := range map[string]string{
		"jan.jansen@example.nl":            `{"email":"jan.jansen@example.nl"}`,
		"a8f3b2c19d7e4f60a1b2c3d4e5f60718": `{"session":"a8f3b2c19d7e4f60a1b2c3d4e5f60718"}`,
		"PIET":                             `{"name":"<PIET>"}`,
	} {
		found := scan(text)
		if len(found) == 0 {
			t.Errorf("scan found nothing in %s", text)
		}
		for _, f := range found {
			if strings.Contains(f, secret) {
				t.Errorf("scan(%s) repeats the match: %q", text, f)
			}
		}
	}
}

func TestCheckValuesFindsPersonalFields(t *testing.T) {
	for _, bad := range []string{
		`{"nickname":"Jan Jansen"}`,
		`{"text":"Ophalen in Utrecht, Kerkstraat 12"}`,
		`{"userId":136082}`,
		`{"conversationId":"a1b2c3d4e5f6"}`,
		`{"user":{"id":42}}`,
		`{"bids":[{"user":{"name":"Piet"}}]}`,
		`{"lat":52.0907,"lon":5.1214}`,
		`{"location":{"cityName":"Assen"}}`,
		`{"id":"A1B2C3"}`,
		`{"conversationId":"ABC123DEF"}`,
		`{"nickname":"JAN"}`,
		`{"city":"UTRECHT"}`,
		`{"password":"HUNTER2"}`,
		`{"token":123456}`,
		`{"message":"PIET"}`,
		`{"conversationIds":["123456"]}`,
		`{"conversationIds":[123456]}`,
		`{"ids":["a1b2c3"]}`,
		`{"text":["Ophalen in Utrecht"]}`,
		`{"user_id":"x9"}`,
		`{"conversationid":"x9"}`,
		`{"content":"hoi"}`,
		`{"description":"hoi"}`,
		`{"key":"abc"}`,
		`{"secret":"abc"}`,
		`{"xsrf":"abc"}`,
		`{"paymentLink":"https://pay.example/x9"}`,
		`{"otp":"123456"}`,
		`{"bsn":"123"}`,
		`{"sessionId":"<COOKIE:x9k2>"}`,
	} {
		var v any
		if err := json.Unmarshal([]byte(bad), &v); err != nil {
			t.Fatal(err)
		}
		if len(checkValues(v, "response.body")) == 0 {
			t.Errorf("checkValues(%s) found nothing", bad)
		}
	}
	for _, good := range []string{
		`{"nickname":"<NAME>","text":"<TEXT>","id":"<MESSAGE_ID>","senderId":-1}`,
		`{"code":"NO_ACCESS_TOKEN","message":"A bearer token is required via the Authorization header"}`,
		`{"code":"USER_BLOCKED","message":"USER_BLOCKED"}`,
		`{"phoneNumber":"","rememberMe":true,"location":null,"messages":[]}`,
		`{"currentMinimumBid":2000,"unreadMessagesCount":3,"isRemovingBidEnabled":true}`,
		`{"conversationIds":["<CONVERSATION_ID>"],"messages":[{"id":"<MESSAGE_ID>","senderId":-1}]}`,
		`{"paymentLink":"https://<PAYMENT_PROVIDER>/<TOKEN>"}`,
	} {
		var v any
		if err := json.Unmarshal([]byte(good), &v); err != nil {
			t.Fatal(err)
		}
		if found := checkValues(v, "response.body"); len(found) != 0 {
			t.Errorf("checkValues(%s) = %v, want nothing", good, found)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for _, bad := range []string{
		"https://www.marktplaats.nl/messages/api/conversations/ab12cd/message",
		"https://www.marktplaats.nl/v/api/bids/123456",
		"https://www.marktplaats.nl/v/api/bids/<LISTING>",
		`https://www.marktplaats.nl/messages/api/rpc/conversations.getMessagesForConversation?input={"json":{"conversationId":"x9k2"}}`,
		"https://www.marktplaats.nl/identity/v2/two-factor-auth-setup/challenge?key=ab12",
		"/identity/v2/login?target=%2Fv%2Fa12345",
	} {
		if len(checkURL(bad, "url")) == 0 {
			t.Errorf("checkURL(%s) found nothing", bad)
		}
	}
	for _, good := range []string{
		"https://www.marktplaats.nl/messages/api/p2p-payment/payment-requests/<PAYMENT_REQUEST_ID>/create-payment",
		`https://www.marktplaats.nl/messages/api/rpc/conversations.getConversations?input={"json":{"limit":100,"offset":0}}`,
		"https://www.marktplaats.nl/identity/v2/two-factor-auth-setup/challenge?key=<VERIFICATION_ID>",
		"/identity/v2/login?target=%2Fmessages",
	} {
		if found := checkURL(good, "url"); len(found) != 0 {
			t.Errorf("checkURL(%s) = %v, want nothing", good, found)
		}
	}
}

func TestCheckHeaders(t *testing.T) {
	for _, bad := range []map[string]string{
		{"cookie": "session=abc"},
		{"x-csrf-token": "abc"},
		{"x-api-key": "abc"},
		{"Content-Type": "application/json"},
		{"cookie": "<COOKIE:session>; mp=1"},
		{"cookie": "<COOKIE:x9k2>"},
	} {
		if len(checkHeaders(bad)) == 0 {
			t.Errorf("checkHeaders(%v) found nothing", bad)
		}
	}
	good := map[string]string{
		"content-type": "application/json", "x-mp-xsrf": "<XSRF_TOKEN>",
		"cookie": "<COOKIE:session>; <COOKIE:aws-waf-token>",
	}
	if found := checkHeaders(good); len(found) != 0 {
		t.Errorf("checkHeaders(%v) = %v, want nothing", good, found)
	}
}

func readFixtures(t *testing.T) map[string]fixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]fixture{}
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".json")
		if name == "flows" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var f fixture
		if err := dec.Decode(&f); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		out[name] = f
	}
	if len(out) == 0 {
		t.Fatal("no fixtures in testdata")
	}
	return out
}

func TestFixturesHaveTheirShape(t *testing.T) {
	methods := map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	for name, f := range readFixtures(t) {
		switch f.Source {
		case "recorded", "public-doc", "synthetic":
		default:
			t.Errorf("%s: source %q", name, f.Source)
		}
		if _, err := time.Parse(time.DateOnly, f.Recorded); err != nil {
			t.Errorf("%s: recorded %q is not a date", name, f.Recorded)
		}
		if !methods[f.Request.Method] {
			t.Errorf("%s: method %q", name, f.Request.Method)
		}
		if u, err := url.Parse(f.Request.URL); err != nil || u.Scheme != "https" || u.Host != "www.marktplaats.nl" {
			t.Errorf("%s: the url is not on https://www.marktplaats.nl", name)
		}
		for _, problem := range checkURL(f.Request.URL, "request.url") {
			t.Errorf("%s: %s holds a real-looking value; use a placeholder", name, problem)
		}
		if loc, ok := f.Response.Headers["location"]; ok {
			for _, problem := range checkURL(loc, "response.headers.location") {
				t.Errorf("%s: %s holds a real-looking value; use a placeholder", name, problem)
			}
		}
		if f.Response.Status < 100 || f.Response.Status > 599 {
			t.Errorf("%s: status %d", name, f.Response.Status)
		}
		for _, body := range []json.RawMessage{f.Request.Body, f.Response.Body} {
			if len(body) == 0 {
				t.Errorf("%s: a body is missing; use null for none", name)
			}
		}
		for _, paths := range [][]string{f.Varies, f.Assumed} {
			for _, path := range paths {
				if !strings.HasPrefix(path, "request.") && !strings.HasPrefix(path, "response.") {
					t.Errorf("%s: path %q", name, path)
				}
			}
		}
		if f.Source == "synthetic" && len(f.Assumed) != 0 {
			t.Errorf("%s: a synthetic fixture is assumed as a whole; drop its assumed list", name)
		}
		if strings.TrimSpace(f.Notes) == "" {
			t.Errorf("%s: no notes", name)
		}
		for _, h := range []map[string]string{f.Request.Headers, f.Response.Headers} {
			for _, problem := range checkHeaders(h) {
				t.Errorf("%s: %s", name, problem)
			}
		}
		for part, body := range map[string]json.RawMessage{"request.body": f.Request.Body, "response.body": f.Response.Body} {
			var v any
			if err := json.Unmarshal(body, &v); err != nil {
				t.Errorf("%s: %s: %v", name, part, err)
				continue
			}
			for _, p := range checkValues(v, part) {
				t.Errorf("%s: %s holds a real-looking value; use a placeholder", name, p)
			}
		}
	}
}

func TestFixturesHoldNoPersonalData(t *testing.T) {
	err := filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ext := filepath.Ext(path)
		if ext != ".json" && ext != ".md" {
			t.Errorf("%s: only .json and .md belong in testdata; raw captures stay out of the repo", path)
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// JSON escapes (@ for @) would hide a leak from the raw scan, so
		// the decoded text of JSON files is scanned too.
		texts := []string{string(raw)}
		if ext == ".json" {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Errorf("%s: %v", path, err)
				return nil
			}
			texts = append(texts, strings.Join(stringsIn(v), "\n"))
		}
		for _, text := range texts {
			for _, leak := range scan(text) {
				t.Errorf("%s: %s", path, leak)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// stringsIn returns every key and string value in a decoded JSON value, and
// decodes strings that hold JSON or URL escapes themselves.
func stringsIn(v any) []string {
	switch v := v.(type) {
	case string:
		out := []string{v}
		var inner any
		if s := strings.TrimSpace(v); strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			if json.Unmarshal([]byte(v), &inner) == nil {
				out = append(out, stringsIn(inner)...)
			}
		}
		if u, err := url.QueryUnescape(v); err == nil && u != v {
			out = append(out, u)
		}
		return out
	case []any:
		var out []string
		for _, x := range v {
			out = append(out, stringsIn(x)...)
		}
		return out
	case map[string]any:
		var out []string
		for k, x := range v {
			out = append(out, k)
			out = append(out, stringsIn(x)...)
		}
		return out
	}
	return nil
}

func TestFlowsNameFixtures(t *testing.T) {
	fixtures := readFixtures(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "flows.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var fl flows
	if err := dec.Decode(&fl); err != nil {
		t.Fatal(err)
	}
	if len(fl.Flows) == 0 {
		t.Fatal("no flows")
	}
	used := map[string]bool{}
	for _, flow := range fl.Flows {
		if flow.Name == "" || len(flow.Steps) == 0 {
			t.Errorf("flow %q is empty", flow.Name)
		}
		for _, step := range flow.Steps {
			if strings.HasPrefix(step, "seller:") {
				continue
			}
			if _, ok := fixtures[step]; !ok {
				t.Errorf("flow %s: no fixture %q", flow.Name, step)
			}
			used[step] = true
		}
	}
	for name := range fixtures {
		if !used[name] {
			t.Errorf("fixture %s is in no flow", name)
		}
	}
}
