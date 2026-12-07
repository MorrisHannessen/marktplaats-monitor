package web

import (
	"strings"
	"testing"
)

func TestAgentsPageHasItsTextInTheHTML(t *testing.T) {
	h := AppHandler(testManager(t))
	for path, want := range map[string][]string{
		"/ai-agents":    {`<html lang="nl">`, "<h1>Laat je AI zoeken. Jij hoort het als het raak is.</h1>", "<code>claude mcp add --transport http marktplaats-monitor http://localhost/mcp</code>", `POST <a href="http://localhost/agent/sign-up">`, `<link rel="alternate" type="text/markdown" href="/ai-agents.md">`, "<title>AI-agents · Marktplaats Monitor</title>", `<meta name="description"`},
		"/en/ai-agents": {`<html lang="en">`, "<h1>Let your AI search. You hear when it&#39;s a hit.</h1>", `href="/en/ai-agents.md"`},
		"/":             {"<h1>Marktplaats Monitor</h1>", `<a href="http://localhost/ai-agents">`, `<link rel="stylesheet" href="/noscript.css">`, "Marktplaats Monitor laden"},
		"/en/":          {"<h1>Marktplaats Monitor</h1>", `<a href="http://localhost/en/ai-agents">`},
	} {
		w := apiRequest(h, "GET", path, "", "", "")
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		for _, s := range want {
			if !strings.Contains(body, s) {
				t.Errorf("%s: no %q", path, s)
			}
		}
	}
	if w := apiRequest(h, "GET", "/en/ai-agents.md", "", "", ""); strings.Contains(w.Body.String(), "http://localhost/ai-agents.md") {
		t.Error("the English Markdown links the Dutch page")
	}
	if w := apiRequest(h, "GET", "/noscript.css", "", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), ".agents-text") {
		t.Fatalf("noscript.css: %d", w.Code)
	}
	for path, want := range map[string]string{"/ai-agents.md": "# Laat je AI zoeken.", "/en/ai-agents.md": "# Let your AI search."} {
		w := apiRequest(h, "GET", path, "", "", "")
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") || !strings.HasPrefix(w.Body.String(), want) || !strings.Contains(w.Body.String(), "## Sign the user up or in, and get a key") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestMarkdownHTMLEscapes(t *testing.T) {
	got := string(markdownHTML("# a <b>\n\n- `<x>` and [l](https://a.example/?q=1&r=2)\n1. one\n\n> quote https://b.example/x."))
	for _, want := range []string{"<h1>a &lt;b&gt;</h1>", "<ul><li><code>&lt;x&gt;</code> and <a href=\"https://a.example/?q=1&amp;r=2\">l</a></li></ul><ol><li>one</li></ol>", `<a href="https://b.example/x">https://b.example/x</a>.`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
}
