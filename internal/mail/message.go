// Package mail writes the emails the app sends, and hands them to an email
// provider over SMTP (#16).
//
// A request never sends anything itself. It puts the email in the outbox in
// Postgres (internal/store), and the web app's outbox loop (internal/outbox)
// sends it with Client. So a request takes the same time whether an email goes
// out or not, and an email is retried while the provider is down.
package mail

import (
	"html/template"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// Kind is what an email is for. The outbox stores it, and the per-account
// limits count by it.
type Kind string

const (
	KindPasswordReset   Kind = "password_reset"
	KindPasswordChanged Kind = "password_changed"
)

// Message is an email's content in its reader's language: a subject, and the
// same text twice, as plain text and as simple HTML. It has no images, no
// tracking pixel and no tracked links.
type Message struct {
	Subject string
	Text    string
	HTML    string
}

// block is a paragraph of an email: its text, then a link and more text. A link
// on its own line (ownLine) comes after a line break, otherwise after a space.
// A button is a link to click, with the link written out below it in the HTML.
type block struct {
	Text, URL, After string
	OwnLine, Button  bool
	// Code is a sign-up code (#18), large and spaced out in the HTML.
	Code bool
	// Lines keeps the line breaks of Text in the HTML too: a visitor's
	// message from the contact form.
	Lines bool
}

// compose writes the blocks as plain text and as HTML, with the footer.
func compose(lang i18n.Lang, subject string, blocks []block) Message {
	var text strings.Builder
	for i, b := range blocks {
		if i > 0 {
			text.WriteString("\n\n")
		}
		text.WriteString(b.Text)
		switch {
		case b.Button:
			text.WriteString(":\n" + b.URL)
		case b.URL != "" && b.OwnLine:
			text.WriteString("\n" + b.URL)
		case b.URL != "":
			text.WriteString(" " + b.URL)
		}
		text.WriteString(b.After)
	}
	footer := i18n.T(lang, "mail.footer")
	text.WriteString("\n\n-- \n" + footer + "\n")
	var html strings.Builder
	err := page.Execute(&html, struct {
		Lang, Subject, ButtonBroken, Footer string
		Blocks                              []block
	}{string(lang), subject, i18n.T(lang, "mail.button_broken"), footer, blocks})
	if err != nil {
		// The template and its data are fixed: only a bug gets here.
		panic(err)
	}
	return Message{Subject: subject, Text: text.String(), HTML: html.String()}
}

// page is the HTML version: one white card, with inline styles, because many
// email apps drop a <style> element.
var page = template.Must(template.New("mail").Funcs(template.FuncMap{
	"lines": func(s string) []string { return strings.Split(s, "\n") },
}).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Subject}}</title></head>
<body style="margin:0;padding:24px 12px;background:#f3f4f6;">
<div style="max-width:560px;margin:0 auto;background:#ffffff;border-radius:12px;padding:32px 28px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5;color:#17181a;">
{{- range .Blocks}}
{{- if .Code}}
<p style="margin:8px 0 24px;font-family:ui-monospace,Menlo,Consolas,monospace;font-size:32px;font-weight:700;letter-spacing:6px;">{{.Text}}</p>
{{- else if .Button}}
<p style="margin:24px 0 8px;"><a href="{{.URL}}" style="display:inline-block;background:#17181a;color:#ffffff;text-decoration:none;font-weight:600;padding:12px 20px;border-radius:8px;">{{.Text}}</a></p>
<p style="margin:0 0 16px;font-size:14px;color:#5b5e66;">{{$.ButtonBroken}}<br><a href="{{.URL}}" style="color:#17181a;word-break:break-all;">{{.URL}}</a></p>
{{- else if .Lines}}
<p style="margin:0 0 16px;padding:12px 16px;background:#f3f4f6;border-radius:8px;overflow-wrap:anywhere;">{{range $i, $line := lines .Text}}{{if $i}}<br>{{end}}{{$line}}{{end}}</p>
{{- else}}
<p style="margin:0 0 16px;">{{.Text}}{{if .URL}}{{if .OwnLine}}<br>{{else}} {{end}}<a href="{{.URL}}" style="color:#17181a;word-break:break-all;">{{.URL}}</a>{{end}}{{.After}}</p>
{{- end}}
{{- end}}
<p style="margin:24px 0 0;font-size:13px;color:#6b6f78;">{{.Footer}}</p>
</div>
</body>
</html>
`))
