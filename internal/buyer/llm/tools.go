package llm

import (
	"fmt"
	"slices"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/guard"
)

// The tools are function tools with strict schemas: OpenAI keeps the
// arguments to the schema, and parse checks them again. Fields a tool doesn't
// always need are nullable, as strict mode wants every field required. Lengths
// and ranges are only in the descriptions; parse and the guards enforce them.

func object(props map[string]any) map[string]any {
	required := make([]string, 0, len(props))
	for k := range props {
		required = append(required, k)
	}
	slices.Sort(required)
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

func str(desc string, maxLen int) map[string]any {
	return map[string]any{"type": "string", "description": fmt.Sprintf("%s At most %d characters.", desc, maxLen)}
}

func cents(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc + " In euro cents, above 0."}
}

func nullable(schema map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range schema {
		out[k] = v
	}
	out["type"] = []any{schema["type"], "null"}
	return out
}

func tool(name guard.Tool, desc string, params map[string]any) map[string]any {
	return map[string]any{"type": "function", "name": string(name), "description": desc, "strict": true, "parameters": params}
}

var reasonField = str("Your short reason, in Dutch, for the log. Not sent to the seller.", 300)

// proposedSchema is the step ask_user proposes; its yes would apply it.
var proposedSchema = map[string]any{"anyOf": []any{object(map[string]any{
	"tool":         map[string]any{"type": "string", "enum": []any{string(guard.SendMessage), string(guard.PlaceBid), string(guard.Accept), string(guard.GiveUp)}},
	"text":         nullable(str("The message, for send_message and accept.", buyer.MaxText)),
	"amount_cents": nullable(cents("The amount, for place_bid and accept.")),
}), map[string]any{"type": "null"}}}

// tools are the tools offered in a state: place_bid only where bidding is
// possible, accept only from negotiating (CanMove allows agreed only from
// there).
//
// After an agreed price (#81): confirm_pickup when picking up is allowed,
// and seller_cancelled.
func tools(state buyer.State, canBid, canPickup bool) []any {
	out := []any{
		tool(guard.SendMessage, "Send one message to the seller, in Dutch, short, as a buyer.", object(map[string]any{
			"text":   str("The message.", buyer.MaxText),
			"reason": reasonField,
		})),
	}
	if canBid {
		out = append(out, tool(guard.PlaceBid, "Place a bid on the listing (Marktplaats' bid button).", object(map[string]any{
			"amount_cents": cents("The bid in euro cents."),
			"reason":       reasonField,
		})))
	}
	if state == buyer.Negotiating {
		out = append(out, tool(guard.Accept, "Agree to a price the seller named or we bid, with a message to the seller.", object(map[string]any{
			"amount_cents": cents("The agreed price in euro cents."),
			"text":         str("The message that says we agree.", buyer.MaxText),
			"reason":       reasonField,
		})))
	}
	if canPickup && (state == buyer.Agreed || state == buyer.PickupPlanned) {
		out = append(out, tool(guard.ConfirmPickup, "Record the pickup the seller agreed to (or a new time the seller moved it to), with a message to the seller confirming it. Use the time the seller said, also outside limits.pickup_times: the user is then asked first.", object(map[string]any{
			"text":        str("The message to the seller that confirms day, time and place.", buyer.MaxText),
			"at":          str("The agreed day and time, Europe/Amsterdam, as YYYY-MM-DD HH:MM.", 16),
			"place":       str("Where, as the seller wrote it; use the <ADDRESS n> placeholder exactly as it appears in the thread.", buyer.MaxPickupPlace),
			"seller_name": nullable(str("The seller's name, if they gave it.", buyer.MaxPickupName)),
			"reason":      reasonField,
		})))
	}
	if state.HasPrice() {
		out = append(out, tool(guard.SellerCancelled, "The seller called the deal off for good (sold it to someone else, won't sell): the negotiation is lost.", object(map[string]any{
			"reason": reasonField,
		})))
	}
	out = append(out,
		tool(guard.AskUser, "Ask the user, when the seller wants to leave Marktplaats, asks for contact details, the price goes above the maximum, or you don't understand the seller.", object(map[string]any{
			"kind":     map[string]any{"type": "string", "enum": []any{string(buyer.AboutPrice), string(buyer.AboutContact), string(buyer.AboutLeaving), string(buyer.AboutScam), string(buyer.AboutUnclear), string(buyer.AboutSomeElse)}},
			"question": str("The question for the user, in Dutch.", buyer.MaxNote),
			"proposed": proposedSchema,
		})),
		tool(guard.Wait, "Do nothing now and look again later, such as when the seller hasn't answered yet.", object(map[string]any{
			"hours":  map[string]any{"type": "integer", "description": fmt.Sprintf("From 1 to %d.", int(buyer.MaxWaitOn.Hours()))},
			"reason": reasonField,
		})),
		tool(guard.GiveUp, "Stop this negotiation: no deal is possible within the limits.", object(map[string]any{
			"reason": reasonField,
		})),
	)
	return out
}
