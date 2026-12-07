package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// Questions to the user (approvals): the agent asks with the step a yes
// applies, and Telegram (#79), the dashboard (#80) and MCP (#99) answer
// through AnswerApproval. The first answer counts; the others get it back.

var (
	ErrApprovalNotFound   = i18n.E("buyer.approval_not_found")
	ErrApprovalAnswered   = i18n.E("buyer.approval_answered")
	ErrApprovalExpired    = i18n.E("buyer.approval_expired")
	ErrApprovalSuperseded = i18n.E("buyer.approval_superseded")
	ErrApprovalCancelled  = i18n.E("buyer.approval_cancelled")
	// ErrApprovalNoLongerHolds is a yes to a step that the rules, the listing
	// or the scam check no longer allow (#132): nothing is applied, and the
	// agent thinks again.
	ErrApprovalNoLongerHolds = i18n.E("buyer.approval_no_longer_holds")
	ErrAnswerInvalid         = i18n.E("buyer.answer_invalid")
)

// Approval is a question to the user. Status is open, answered, expired,
// superseded or cancelled; an open question past its time reads as expired.
type Approval struct {
	ID            string             `json:"id"`
	NegotiationID string             `json:"negotiation_id"`
	Kind          buyer.QuestionKind `json:"kind"`
	SpendsMoney   bool               `json:"spends_money"`
	Note          string             `json:"note"`
	Step          json.RawMessage    `json:"step"`
	SeenSeq       int64              `json:"seen_seq"`
	CreatedMS     int64              `json:"created_ms"`
	ExpiresMS     int64              `json:"expires_ms"`
	Status        string             `json:"status"`
	Answer        string             `json:"answer,omitempty"`
	AnswerText    string             `json:"answer_text,omitempty"`
	AnsweredMS    *int64             `json:"answered_ms,omitempty"`
	AnsweredVia   string             `json:"answered_via,omitempty"`
}

func approvalView(a db.Approval, now time.Time) Approval {
	status := a.Status
	if status == "open" && !a.ExpiresAt.After(now) {
		status = "expired"
	}
	out := Approval{ID: a.ID, NegotiationID: a.NegotiationID, Kind: buyer.QuestionKind(a.Kind), SpendsMoney: a.SpendsMoney, Note: a.Note,
		Step: json.RawMessage(a.Step), SeenSeq: a.SeenSeq, CreatedMS: a.CreatedAt.UnixMilli(), ExpiresMS: a.ExpiresAt.UnixMilli(),
		Status: status, Answer: valueOf(a.Answer), AnswerText: a.AnswerText, AnsweredVia: valueOf(a.AnsweredVia)}
	if a.Status == "answered" {
		out.AnsweredMS = msOf(a.ClosedAt)
	}
	return out
}

// Ask asks the user a question, as the step of the claim that holds the
// negotiation: it waits for the user until the question is answered, expires
// (the agent is woken then) or the seller writes again.
func (s *Store) Ask(ctx context.Context, id, claimID string, question buyer.Question, now time.Time) (Approval, error) {
	var out Approval
	if err := question.Validate(now); err != nil {
		return out, err
	}
	step, err := json.Marshal(question.Step)
	if err != nil {
		return out, err
	}
	var scam []byte
	if question.Scam != nil {
		if scam, err = json.Marshal(question.Scam); err != nil {
			return out, err
		}
	}
	err = s.InTx(ctx, func(q *db.Queries) error {
		n, err := lockClaimed(ctx, q, id, claimID, question.Step.SeenSeq, now)
		if err != nil {
			return err
		}
		a, err := askIn(ctx, q, &n, question, step, scam, now)
		if err != nil {
			return err
		}
		out = approvalView(a, now)
		return q.MarkStepApplied(ctx, db.MarkStepAppliedParams{ID: id, ClaimID: claimID, Now: now})
	})
	return out, err
}

// askIn stores question on the locked negotiation n and waits for the user.
func askIn(ctx context.Context, q *db.Queries, n *db.Negotiation, question buyer.Question, step, scam []byte, now time.Time) (db.Approval, error) {
	from := buyer.State(n.State)
	if !buyer.CanAsk(from) || question.Step.To != "" && !buyer.CanMove(from, question.Step.To) {
		return db.Approval{}, ErrNegotiationNotAllowed
	}
	a, err := q.InsertApproval(ctx, db.InsertApprovalParams{NegotiationID: n.ID, Kind: string(question.Kind), SpendsMoney: question.SpendsMoney,
		Note: question.Note, Step: step, SeenSeq: question.Step.SeenSeq, CreatedAt: now, ExpiresAt: question.ExpiresAt, Scam: scam})
	if err != nil {
		return a, err
	}
	if err := addEvent(ctx, q, n.ID, event{kind: eventQuestion, actor: byAI, approval: a.ID, body: question.Note}, now); err != nil {
		return a, err
	}
	if question.Kind == buyer.AboutUnclear {
		// Asked after too many failures (#78): the count starts again with
		// the question, and only when it is stored.
		if err := q.ResetNegotiationErrors(ctx, n.ID); err != nil {
			return a, err
		}
	}
	resume := string(from)
	n.State, n.ResumeState = string(buyer.WaitingForYou), &resume
	if err := setState(ctx, q, n, now); err != nil {
		return a, err
	}
	if err := addEvent(ctx, q, n.ID, event{kind: eventState, actor: byAI, from: from, to: buyer.WaitingForYou}, now); err != nil {
		return a, err
	}
	return a, wake(ctx, q, n.ID, question.ExpiresAt, now)
}

// AnswerInput is an answer to a question, from one channel.
type AnswerInput struct {
	ApprovalID string
	// Account is who answers; only the negotiation's own account can.
	Account string
	Answer  buyer.Answer
	// Text is the user's own words, for Instruct and Write.
	Text string
	Via  buyer.Channel
	// From is the chat or the key it came from; "" for the dashboard.
	From string
	// Chat is the Telegram chat it came from, 0 for none: it must still be
	// linked to Account, and its pending own answer to the question ends.
	Chat int64
	// Update is the Telegram update it answers, 0 for none: it is confirmed
	// in the same transaction.
	Update int64
}

// AnswerResult is a question after an answer: the one this answer made, or
// the first one with ErrApprovalAnswered. Newer is the question that
// replaced it, with ErrApprovalSuperseded, when there is one yet.
type AnswerResult struct {
	Approval Approval  `json:"approval"`
	Newer    *Approval `json:"newer,omitempty"`
}

// AnswerApproval answers a question for every channel; the first answer
// counts. Yes applies exactly the step the question holds; Write queues the
// user's text as their own message; Stop ends the negotiation; No and
// Instruct wake the agent with the answer. A second answer gets
// ErrApprovalAnswered and the first, an expired question ErrApprovalExpired,
// one the seller overtook ErrApprovalSuperseded, and one closed by pausing,
// taking over or ending the negotiation ErrApprovalCancelled.
func (s *Store) AnswerApproval(ctx context.Context, in AnswerInput, now time.Time) (AnswerResult, error) {
	var out AnswerResult
	if !uuidPattern.MatchString(in.ApprovalID) || !uuidPattern.MatchString(in.Account) {
		return out, ErrApprovalNotFound
	}
	if !in.Answer.Valid() || !in.Answer.CheckText(in.Text) || !in.Via.Valid() || !buyer.TextOK(in.From, 200) {
		return out, ErrAnswerInvalid
	}
	var refused error
	// A yes applies a step held for up to two days: what the app knows of the
	// listing and its scam check now is read first, outside the transaction
	// (MongoDB), and the step checked against it in there (#132). A product
	// check landing in between (the time this answer takes) is missed. When
	// they can't be read, a yes that would apply fails, and can be given
	// again: nothing is applied unchecked. An answer the question no longer
	// takes still gets its own error.
	var held heldFacts
	var heldErr error
	if in.Answer == buyer.Yes {
		held, heldErr = s.heldFacts(ctx, in.ApprovalID, in.Account, now)
	}
	answer := func(q *db.Queries) error {
		// The account first, then the chat, then the negotiation: deleting an
		// account takes them in that order too, so they never wait on each
		// other. It also checks the account may use the buyer now: an admin
		// (until #83) that isn't blocked or deleted, whichever channel this
		// comes from.
		if err := buyerAllowed(ctx, q, in.Account); err != nil {
			return err
		}
		if err := lockBuyerChat(ctx, q, in.Chat, in.Account); err != nil {
			return err
		}
		first, err := q.ApprovalOf(ctx, in.ApprovalID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && first.UserID != in.Account {
			return ErrApprovalNotFound
		}
		if err != nil {
			return err
		}
		// The negotiation first, then the question again: another answer may
		// have come in while this one waited for the lock.
		n, err := q.LockNegotiation(ctx, first.NegotiationID)
		if err != nil {
			return err
		}
		row, err := q.ApprovalOf(ctx, in.ApprovalID)
		if err != nil {
			return err
		}
		// Waiting for the lock takes time: the deadline is checked after it.
		at, err := afterLock(ctx, q, now)
		if err != nil {
			return err
		}
		current := approvalRow(row)
		out.Approval = approvalView(current, now)
		switch {
		case current.Status == "answered":
			refused = ErrApprovalAnswered
			return nil
		case current.Status == "expired" || current.Status == "open" && !current.ExpiresAt.After(at):
			refused = ErrApprovalExpired
			return nil
		case current.Status == "cancelled":
			// The user paused, took over or ended the negotiation.
			refused = ErrApprovalCancelled
			return nil
		case current.Status != "open":
			refused = ErrApprovalSuperseded
			if newer, err := q.OpenApproval(ctx, n.ID); err == nil {
				view := approvalView(newer, now)
				out.Newer = &view
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			return nil
		}
		// Something changed after the question was asked that didn't close it
		// (a send failed): it no longer holds, and nothing it proposed is
		// applied.
		changed, err := q.WroteAfter(ctx, db.WroteAfterParams{NegotiationID: n.ID, Seq: current.SeenSeq})
		if err != nil {
			return err
		}
		if changed {
			if err := closeQuestion(ctx, q, &n, "superseded", byApp, true, now); err != nil {
				return err
			}
			out.Approval.Status = "superseded"
			refused = ErrApprovalSuperseded
			return nil
		}
		if in.Answer == buyer.Yes {
			if heldErr != nil {
				return heldErr
			}
			why, err := recheckHeld(ctx, q, &n, current, held)
			if err != nil {
				return err
			}
			if why != "" {
				// It no longer holds: closed, the reason kept, and the agent
				// thinks again.
				if err := closeQuestion(ctx, q, &n, "superseded", byApp, true, now); err != nil {
					return err
				}
				if err := addEvent(ctx, q, n.ID, event{kind: eventReason, actor: byApp, reason: why}, now); err != nil {
					return err
				}
				out.Approval.Status = "superseded"
				refused = ErrApprovalNoLongerHolds
				return wake(ctx, q, n.ID, now, now)
			}
		}
		a, err := q.AnswerApproval(ctx, db.AnswerApprovalParams{ID: current.ID, Answer: string(in.Answer), AnswerText: in.Text,
			AnsweredBy: in.Account, AnsweredVia: string(in.Via), AnsweredFrom: in.From, Now: now})
		if err != nil {
			return err
		}
		out.Approval = approvalView(a, now)
		data, err := json.Marshal(map[string]string{"answer": string(in.Answer), "via": string(in.Via)})
		if err != nil {
			return err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: eventAnswer, actor: byUser, approval: a.ID, body: in.Text, data: data}, now); err != nil {
			return err
		}
		if err := resumeFromQuestion(ctx, q, &n, byUser, now); err != nil {
			return err
		}
		switch in.Answer {
		case buyer.Yes:
			var step buyer.Step
			if err := json.Unmarshal(a.Step, &step); err != nil {
				return err
			}
			if err := step.Validate(); err != nil {
				return err
			}
			// The AI wrote it, so the first message says so (#71); the yes
			// allowed it, also over the caps on money (#83).
			disclose, err := s.disclosure(ctx, q, &n)
			if err != nil {
				return err
			}
			rule, err := json.Marshal(map[string]string{"rule": RuleYes, "approval": a.ID, "via": string(in.Via)})
			if err != nil {
				return err
			}
			if err := applyStep(ctx, q, &n, a.ID, approvalKey+a.ID, step, byUser, rule, disclose, now); err != nil {
				return err
			}
		case buyer.Write:
			if err := queueAction(ctx, q, &n, approvalKey+a.ID+":write", a.ID, 0, buyer.SendMessage, in.Text, nil, byUser, now); err != nil {
				return err
			}
		case buyer.Stop:
			return move(ctx, q, &n, buyer.Cancelled, 0, byUser, "stop", now)
		}
		return wake(ctx, q, n.ID, now, now)
	}
	err := s.InTx(ctx, func(q *db.Queries) error {
		if err := answer(q); err != nil {
			return err
		}
		if in.Chat != 0 {
			if _, err := q.DeletePendingAnswerFor(ctx, db.DeletePendingAnswerForParams{ChatID: in.Chat, ApprovalID: in.ApprovalID}); err != nil {
				return err
			}
		}
		return confirmUpdate(ctx, q, in.Update, now)
	})
	if err != nil {
		return AnswerResult{}, err
	}
	return out, refused
}

func approvalRow(r db.ApprovalOfRow) db.Approval {
	return db.Approval{ID: r.ID, NegotiationID: r.NegotiationID, Kind: r.Kind, SpendsMoney: r.SpendsMoney, Note: r.Note, Step: r.Step,
		SeenSeq: r.SeenSeq, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, Status: r.Status, ClosedAt: r.ClosedAt, Answer: r.Answer,
		AnswerText: r.AnswerText, AnsweredBy: r.AnsweredBy, AnsweredVia: r.AnsweredVia, AnsweredFrom: r.AnsweredFrom, Scam: r.Scam}
}
