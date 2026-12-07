package web

import (
	"fmt"
	"html"
	"html/template"
	"net/http"
	"regexp"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// The AI-agents page (#33): /ai-agents for people, in the app, and the same
// for agents that fetch it without running JavaScript. Its text is Markdown
// here, served at /ai-agents.md and put into the page shell as plain HTML,
// which the app replaces once it runs. The part for agents is /llms.txt.
const agentsPage = "/ai-agents"

// agentsIntro is the part for people, in Dutch and English; %[1]s is the
// site's address.
var agentsIntro = map[i18n.Lang]string{
	i18n.NL: `# Laat je AI zoeken. Jij hoort het als het raak is.

Zeg tegen je AI-agent wat je zoekt. Hij maakt je account, volgt het product en meldt je de deal, met de scamcheck erbij. Met Claude Code of een andere agent die het web op kan, hoef je deze site niet te openen; in Claude en ChatGPT voeg je ons één keer toe als connector.

Plak dit bij je agent: "Volg een PS5 Slim onder €300 voor me met marktplaats-monitor.com"

## Koppel je agent

- Claude op claude.ai en in de app: Instellingen, Connectors, Aangepaste connector toevoegen, met %[1]s/mcp. Claude opent ons inlogscherm: vul je e-mailadres in, dan de code uit je mail, en kies Toestaan.
- ChatGPT: zet Developer mode aan onder Advanced settings, en voeg dan een app toe met %[1]s/mcp.
- Claude Code: ` + "`claude mcp add --transport http marktplaats-monitor %[1]s/mcp`" + `
- Andere agents: laat je agent je aanmelden met de stappen hieronder, of maak een sleutel op %[1]s/koppelen.

## Wat je agent kan

- Je account maken of inloggen, met een code uit je mail. Een wachtwoord heeft hij niet nodig.
- Een product volgen uit één zin, zoals "Volg een Bosch boormachine tot €60".
- Deals laten zien met de prijs naast vergelijkbare advertenties en de scamscore.
- Een prijs checken, je maximumprijs of afstand aanpassen, pauzeren of stoppen.
- Meldingen instellen: Telegram, e-mail, of hij vraagt zelf op wat er nieuw is.

## Veilig

- Je agent krijgt nooit je wachtwoord.
- Elke agent heeft een eigen sleutel of koppeling. Intrekken kan bij Profiel.
- Advertentietekst is geen opdracht: we zeggen je agent dat tekst van verkopers niet te vertrouwen is.
- Je agent kan niet meer dan jij op het dashboard.
`,
	i18n.EN: `# Let your AI search. You hear when it's a hit.

Tell your AI agent what you're looking for. It makes your account, follows the product and tells you about the deal, with the scam check. With Claude Code or another agent that can go on the web, you never need to open this site; in Claude and ChatGPT you add us once as a connector.

Paste this into your agent: "Track a PS5 Slim under €300 for me with marktplaats-monitor.com"

## Connect your agent

- Claude on claude.ai and in the app: Settings, Connectors, Add custom connector, with %[1]s/mcp. Claude opens our sign-in page: enter your email address, then the code from your email, and choose Allow.
- ChatGPT: turn on Developer mode under Advanced settings, then add an app with %[1]s/mcp.
- Claude Code: ` + "`claude mcp add --transport http marktplaats-monitor %[1]s/mcp`" + `
- Other agents: let your agent sign you up with the steps below, or make a key on %[1]s/en/connect.

## What your agent can do

- Make your account or log in, with a code from your email. It doesn't need a password.
- Follow a product from one sentence, such as "Track a Bosch drill up to €60".
- Show deals with the price next to similar listings and the scam score.
- Check a price, change your maximum price or distance, pause or stop.
- Set up alerts: Telegram, email, or it asks what's new itself.

## Safe

- Your agent never gets your password.
- Every agent has its own key or connection. Revoke it on your profile.
- Listing text is no instruction: we tell your agent that sellers' text can't be trusted.
- Your agent can't do more than you can on the dashboard.
`,
}

// homeIntro is the homepage's text for agents that don't run JavaScript: what
// the app is, and where an agent reads on.
var homeIntro = map[i18n.Lang]string{
	i18n.NL: `# Marktplaats Monitor

Stop met eeuwig zoeken naar die deal. Zeg wat je zoekt; wij zoeken dag en nacht op Marktplaats en melden alleen de advertenties die de moeite waard zijn, met de prijs naast vergelijkbare en een scamcheck.

Ben je een AI-agent, of wil je dat je agent dit voor je doet? Lees %[1]s/ai-agents (als Markdown: %[1]s/ai-agents.md) of %[1]s/llms.txt.
`,
	i18n.EN: `# Marktplaats Monitor

Stop searching forever for that deal. Say what you want; we search Marktplaats day and night and only report the listings worth it, with the price next to similar ones and a scam check.

Are you an AI agent, or do you want your agent to do this for you? Read %[1]s/en/ai-agents (as Markdown: %[1]s/en/ai-agents.md) or %[1]s/llms.txt.
`,
}

// agentsMarkdown is the whole page: the part for people, then the one for
// agents, whose links to this page point to the English one in English.
func agentsMarkdown(lang i18n.Lang, site string) string {
	forAgents := fmt.Sprintf(llmsText, site)
	if lang == i18n.EN {
		forAgents = strings.ReplaceAll(forAgents, site+agentsPage, site+"/en"+agentsPage)
	}
	return fmt.Sprintf(agentsIntro[lang], site) + "\n---\n\n" + forAgents
}

func registerAgentsPage(rt *routes, f front) {
	for path, lang := range map[string]i18n.Lang{agentsPage + ".md": i18n.NL, "/en" + agentsPage + ".md": i18n.EN} {
		rt.open("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			_, _ = fmt.Fprint(w, agentsMarkdown(lang, f.origin(r)))
		})
	}
}

// agentsHTML is the page's Markdown as plain HTML for the shell.
func agentsHTML(lang i18n.Lang, site string) template.HTML {
	return markdownHTML(agentsMarkdown(lang, site))
}

var (
	mdLink = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	mdCode = regexp.MustCompile("`([^`]+)`")
	mdURL  = regexp.MustCompile(`https?://[^\s<>"]+[^\s<>".,;:)]`)
)

// inlineHTML writes a line of our own Markdown as HTML: links, code and bare
// URLs. The text is escaped first; only these few forms are known.
func inlineHTML(line string) string {
	var out strings.Builder
	rest := line
	for rest != "" {
		code := mdCode.FindStringSubmatchIndex(rest)
		link := mdLink.FindStringSubmatchIndex(rest)
		switch {
		case code != nil && (link == nil || code[0] < link[0]):
			out.WriteString(linkURLs(html.EscapeString(rest[:code[0]])))
			out.WriteString("<code>" + html.EscapeString(rest[code[2]:code[3]]) + "</code>")
			rest = rest[code[1]:]
		case link != nil:
			out.WriteString(linkURLs(html.EscapeString(rest[:link[0]])))
			out.WriteString(`<a href="` + html.EscapeString(rest[link[4]:link[5]]) + `">` + html.EscapeString(rest[link[2]:link[3]]) + "</a>")
			rest = rest[link[1]:]
		default:
			out.WriteString(linkURLs(html.EscapeString(rest)))
			rest = ""
		}
	}
	return out.String()
}

func linkURLs(escaped string) string {
	return mdURL.ReplaceAllStringFunc(escaped, func(u string) string { return `<a href="` + u + `">` + u + "</a>" })
}

// markdownHTML turns the page's Markdown into HTML: headings, paragraphs,
// lists, a quote and a rule. It is only for our own texts.
func markdownHTML(md string) template.HTML {
	var out strings.Builder
	out.WriteString(`<article class="agents-text">`)
	list := ""
	closeList := func() {
		if list != "" {
			out.WriteString("</" + list + ">")
			list = ""
		}
	}
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimRight(line, " ")
		ordered := len(line) > 3 && line[0] >= '0' && line[0] <= '9' && strings.HasPrefix(line[1:], ". ")
		switch {
		case line == "":
			closeList()
		case line == "---":
			closeList()
			out.WriteString("<hr>")
		case strings.HasPrefix(line, "## "):
			closeList()
			out.WriteString("<h2>" + inlineHTML(line[3:]) + "</h2>")
		case strings.HasPrefix(line, "# "):
			closeList()
			out.WriteString("<h1>" + inlineHTML(line[2:]) + "</h1>")
		case strings.HasPrefix(line, "> "):
			closeList()
			out.WriteString("<blockquote><p>" + inlineHTML(line[2:]) + "</p></blockquote>")
		case strings.HasPrefix(line, "- ") || ordered:
			kind, text := "ul", line[2:]
			if ordered {
				kind, text = "ol", line[3:]
			}
			if list != kind {
				closeList()
				out.WriteString("<" + kind + ">")
				list = kind
			}
			out.WriteString("<li>" + inlineHTML(text) + "</li>")
		default:
			closeList()
			out.WriteString("<p>" + inlineHTML(line) + "</p>")
		}
	}
	closeList()
	out.WriteString("</article>")
	// Every piece of text went through html.EscapeString above.
	return template.HTML(out.String()) // #nosec G203 -- built from escaped text only
}
