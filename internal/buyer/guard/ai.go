package guard

import "regexp"

// The AI says it is one (#71, art. 50 of the EU AI Act): the store adds a line
// to its first message, and the guards keep it honest. Our text never says
// it isn't an AI, and when a seller asks, the user answers, not the AI. Both
// questions hold no step, so a yes can't send a denial.

// deniesAI is our text saying it isn't an AI, or that a person writes.
var deniesAI = regexp.MustCompile(`\b(?:ik\s+ben|ben\s+ik|dit\s+is)\s+(?:echt\s+|zeker\s+)?(?:geen|niet\s+een)\s+(?:bot|robot|ai|a\.i\.|computer|chatbot|programma|assistent)\b` +
	`|\b(?:ik\s+ben|ben\s+ik)\s+(?:gewoon\s+)?(?:een\s+)?(?:echt(?:e)?\s+(?:persoon|mens)|mens\s+van\s+vlees)\b` +
	`|\bgeen\s+(?:bot|robot|ai|chatbot)\s*[,.!]?\s*(?:hoor|echt|haha)\b` +
	`|\bi\s*(?:am|'m)\s+(?:not\s+(?:a\s+|an\s+)?(?:bot|robot|ai)|a\s+real\s+person|(?:a\s+)?human)\b`)

// asksIfAI is a seller asking whether they talk to an AI or a person.
var asksIfAI = regexp.MustCompile(`\b(?:ben|bent)\s+(?:je|jij|u)\s+(?:wel\s+)?(?:een\s+)?(?:bot|robot|ai|a\.i\.|computer|chatbot|echt(?:e)?\s+(?:persoon|mens)|mens)\b` +
	`|\b(?:praat|chat|spreek)\s+ik\s+(?:nu\s+)?met\s+(?:een\s+)?(?:bot|robot|ai|computer|chatbot|mens|echt(?:e)?\s+persoon)\b` +
	`|\bis\s+dit\s+(?:een\s+)?(?:bot|robot|ai|chatbot|automatisch)\b` +
	`|\bare\s+you\s+(?:a\s+|an\s+)?(?:bot|robot|ai|human|real)\b`)

// DeniesAI reports whether text says it isn't written by an AI.
func DeniesAI(text string) bool { return deniesAI.MatchString(normalize(text)) }

// AsksIfAI reports whether a seller's text asks if they talk to an AI.
func AsksIfAI(text string) bool { return asksIfAI.MatchString(normalize(text)) }
