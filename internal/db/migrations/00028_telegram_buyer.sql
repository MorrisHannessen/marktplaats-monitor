-- The AI buyer in Telegram (#79): which message in which chat shows a
-- question, a negotiation's status or a notice of its own, and a chat that is
-- typing its own answer. The texts are made when sent; only IDs and a short
-- state are kept here. See docs/TELEGRAM.md.
--
-- There is no foreign key to telegram_chats: an account that links another
-- chat changes its row's chat_id in place. A row whose chat is no longer its
-- account's, whose account was deleted, or whose negotiation or question was
-- deleted or blanked is made neutral in Telegram by the sender and then
-- deleted, so no seller's words stay behind. A row without an account
-- (user_id NULL: the account is gone, or the chat linked again and starts
-- afresh) only waits for that.
--
-- The previous build still runs on this: it only adds tables that build
-- doesn't read.

-- +goose Up

CREATE TABLE telegram_buyer_messages (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  negotiation_id uuid REFERENCES negotiations ON DELETE SET NULL,
  -- The question a "question" message asks.
  approval_id uuid REFERENCES approvals ON DELETE SET NULL,
  -- question: asks approval_id, with buttons; status: one per negotiation and
  -- chat, edited with each step; notice: a message of its own for the event
  -- event_seq (an idle notice, the end), so the phone gives a push.
  kind text NOT NULL CHECK (kind IN ('question', 'status', 'notice')),
  user_id uuid REFERENCES users ON DELETE SET NULL,
  chat_id bigint NOT NULL,
  event_seq bigint CHECK ((kind = 'notice') = (event_seq IS NOT NULL)),
  -- Telegram's ID of the message; NULL until it was sent.
  message_id bigint,
  -- What the message shows now: a question's state ("open", "expired",
  -- "answered:yes:telegram", …), "events" for a status message, "sent" for a
  -- notice. shown_seq: the negotiation's last event a status message took in.
  -- from_seq: a status message only lists the events after it, so a chat
  -- never sees what happened before it could.
  shown text NOT NULL DEFAULT '',
  shown_seq bigint NOT NULL DEFAULT 0 CHECK (shown_seq >= 0),
  from_seq bigint NOT NULL DEFAULT 0 CHECK (from_seq >= 0),
  -- Refusals of this message alone, and the last reason.
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  error text NOT NULL DEFAULT '',
  -- Not tried again before this (Telegram asked to wait, for a chat that is
  -- no longer linked).
  not_before timestamptz,
  -- A first send that started and has no outcome yet: found set, it was
  -- interrupted, and Telegram may have the message.
  sending_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
-- One message per question, negotiation or notice and chat, among the rows
-- that still have their account.
CREATE UNIQUE INDEX telegram_buyer_messages_approval_idx ON telegram_buyer_messages (approval_id, chat_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX telegram_buyer_messages_status_idx ON telegram_buyer_messages (negotiation_id, chat_id) WHERE kind = 'status' AND user_id IS NOT NULL;
CREATE UNIQUE INDEX telegram_buyer_messages_notice_idx ON telegram_buyer_messages (negotiation_id, chat_id, event_seq) WHERE kind = 'notice' AND user_id IS NOT NULL;
-- Find the rows of a deleted negotiation, question or account.
CREATE INDEX telegram_buyer_messages_negotiation_idx ON telegram_buyer_messages (negotiation_id);
CREATE INDEX telegram_buyer_messages_question_idx ON telegram_buyer_messages (approval_id);
CREATE INDEX telegram_buyer_messages_user_idx ON telegram_buyer_messages (user_id);
CREATE INDEX telegram_buyer_messages_chat_idx ON telegram_buyer_messages (chat_id);
-- The questions whose message can still change.
CREATE INDEX telegram_buyer_messages_asking_idx ON telegram_buyer_messages (id) WHERE kind = 'question' AND shown IN ('', 'open', 'waiting');

-- What already happened is not sent: every chat linked now starts after the
-- last event of each negotiation of its account. All accounts, also those
-- that can't use the buyer now: one that can later doesn't get its past.
INSERT INTO telegram_buyer_messages (negotiation_id, kind, user_id, chat_id, shown, shown_seq, from_seq)
SELECT n.id, 'status', n.user_id, c.chat_id, 'events', n.event_seq, n.event_seq
FROM negotiations n JOIN telegram_chats c ON c.user_id = n.user_id
WHERE n.texts_cleared_at IS NULL;

-- A chat that pressed Zelf antwoorden: its next plain message answers the
-- question. One per chat; a new press replaces it.
CREATE TABLE telegram_pending_answers (
  chat_id bigint PRIMARY KEY,
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  approval_id uuid NOT NULL REFERENCES approvals ON DELETE CASCADE,
  -- The prompt the bot sent with a force reply; NULL until it was sent.
  prompt_message_id bigint,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  CHECK (expires_at > created_at)
);
CREATE INDEX telegram_pending_answers_approval_idx ON telegram_pending_answers (approval_id);
CREATE INDEX telegram_pending_answers_user_idx ON telegram_pending_answers (user_id);

-- +goose Down

DROP TABLE telegram_pending_answers;
DROP TABLE telegram_buyer_messages;
