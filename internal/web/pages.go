package web

import (
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// englishPage maps each Dutch app page to the same page in English. Dutch
// lives at the root, English under /en/ (#29). The frontend has the same table
// (frontend/src/router.ts).
var englishPage = map[string]string{
	"/":              "/en/",
	"/starten":       "/en/start",
	"/account-maken": "/en/sign-up",
	"/inloggen":      "/en/log-in",
	"/koppelen":      "/en/connect",
	// The pages behind the footer links.
	"/tips-tegen-oplichting": "/en/scam-tips",
	"/contact":               "/en/contact",
	"/privacy":               "/en/privacy",
	"/voorwaarden":           "/en/terms",
	// Password reset (#16), and the account page with its links (#17).
	"/wachtwoord-vergeten": "/en/forgot-password",
	"/nieuw-wachtwoord":    "/en/new-password",
	"/account":             "/en/account",
	"/account-verwijderd":  "/en/account-deleted",
	"/e-mail-bevestigen":   "/en/confirm-email",
	"/e-mail-terugzetten":  "/en/undo-email",
	// The link in the sign-up email (#18).
	"/account-bevestigen": "/en/confirm-account",
	// Toestaan for an app that signs in with OAuth, such as Claude (#33).
	"/oauth/authorize": "/en/oauth/authorize",
	// The page for people and agents about using the app through an agent.
	"/ai-agents": "/en/ai-agents",
}

// dutchPage is englishPage the other way round.
var dutchPage = func() map[string]string {
	m := make(map[string]string, len(englishPage))
	for nl, en := range englishPage {
		m[en] = nl
	}
	return m
}()

// appPages are the pages the app routes itself, in both languages: sign-up,
// connecting a client, and the pages behind the footer links. They all get the
// same app shell, signed in or not. Any other address gets the shell with a
// 404 (serveNotFound), and the app shows its 404 page.
var appPages = func() map[string]bool {
	m := map[string]bool{}
	for nl, en := range englishPage {
		m[nl], m[en] = true, true
	}
	return m
}()

// pageLang returns the language of an app page and its Dutch path.
func pageLang(path string) (lang i18n.Lang, dutch string) {
	if nl, ok := dutchPage[path]; ok {
		return i18n.EN, nl
	}
	return i18n.NL, path
}

// pageIn is the path of a Dutch page in lang.
func pageIn(lang i18n.Lang, dutch string) string {
	if lang == i18n.EN {
		return englishPage[dutch]
	}
	return dutch
}

// visitorLang is the language a visitor without an /en/ link asks for: the
// language cookie the switch sets, else the browser's Accept-Language. ok is
// false when neither says anything.
func visitorLang(r *http.Request) (i18n.Lang, bool) {
	if c, err := r.Cookie(i18n.Cookie); err == nil {
		if lang, ok := i18n.Parse(c.Value); ok {
			return lang, true
		}
	}
	return i18n.FromAcceptLanguage(r.Header.Get("Accept-Language"))
}

//go:embed shell.html
var shellHTML string

var shellTemplate = template.Must(template.New("shell").Parse(shellHTML))

// servePage writes the app shell for an app page, in the page's language,
// with links to the page in both languages for search engines.
//
// A Dutch page redirects to its English counterpart when the visitor asks for
// English (the cookie, or else the browser). An English page never redirects:
// an /en/ link is an explicit choice.
func servePage(w http.ResponseWriter, r *http.Request, f front) {
	lang, dutch := pageLang(r.URL.Path)
	w.Header().Add("Vary", "Accept-Language, Cookie")
	if lang == i18n.NL {
		if want, ok := visitorLang(r); ok && want == i18n.EN {
			to := pageIn(i18n.EN, dutch)
			if r.URL.RawQuery != "" {
				to += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
	}
	origin := "http://" + r.Host
	if f.https(r) {
		origin = "https://" + r.Host
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := map[string]any{
		"Lang":      lang,
		"Title":     i18n.T(lang, "shell.title"),
		"Loading":   i18n.T(lang, "shell.loading"),
		"NoScript":  i18n.T(lang, "shell.noscript"),
		"Canonical": origin + r.URL.Path,
		"Dutch":     origin + dutch,
		"English":   origin + pageIn(i18n.EN, dutch),
	}
	// The AI-agents page has its text in the HTML, for an agent that fetches
	// it without running JavaScript, and says where the Markdown is.
	if dutch == "/" {
		data["Prerender"] = markdownHTML(fmt.Sprintf(homeIntro[lang], f.origin(r)))
	}
	if dutch == agentsPage {
		data["Title"] = i18n.T(lang, "shell.agents_title")
		data["Description"] = i18n.T(lang, "shell.agents_description")
		data["Prerender"] = agentsHTML(lang, f.origin(r))
		data["Markdown"] = pageIn(lang, agentsPage) + ".md"
	}
	_ = shellTemplate.Execute(w, data)
}

// serveNotFound writes the app shell with status 404, for an address that
// isn't a page; the app shows its 404 page. The language is English under
// /en/, else what the visitor asks for. There are no links to the page in
// other languages: it doesn't exist in any.
func serveNotFound(w http.ResponseWriter, r *http.Request) {
	lang := i18n.NL
	if strings.HasPrefix(r.URL.Path, "/en/") {
		lang = i18n.EN
	} else if want, ok := visitorLang(r); ok {
		lang = want
	}
	w.Header().Add("Vary", "Accept-Language, Cookie")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == "HEAD" {
		return
	}
	_ = shellTemplate.Execute(w, map[string]any{
		"Lang":     lang,
		"Title":    i18n.T(lang, "shell.not_found"),
		"Loading":  i18n.T(lang, "shell.loading"),
		"NoScript": i18n.T(lang, "shell.noscript"),
	})
}
