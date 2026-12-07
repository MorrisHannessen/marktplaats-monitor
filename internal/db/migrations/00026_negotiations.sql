-- The AI buyer's negotiations (#77): one record per account and listing the
-- buyer works on, with every message, bid, question and decision in order.
-- The agent (#78), Telegram (#79), the dashboard (#80) and MCP (#99) read and
-- write these through internal/store; the states and their moves are in
-- internal/buyer. See docs/BUYER.md.
--
-- The previous build still runs on this: it only adds tables that build
-- doesn't read. seller_messages stays until the buyer replaces the drafts.

-- +goose Up

-- One per account and listing while it is open; a new one can start after the
-- last one ended. The listing's title, link and price are copied at the start,
-- so the history still reads after MongoDB pruned the listing.
CREATE TABLE negotiations (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  -- The product. Watches are archived, not deleted: this only follows the
  -- account's own cascade.
  watch_id uuid NOT NULL REFERENCES watches ON DELETE CASCADE,
  item_id text NOT NULL CHECK (item_id ~ '^[ma][0-9]+$'),
  -- NULL when the listing shows no seller.
  seller_id bigint CHECK (seller_id > 0),
  title text NOT NULL,
  url text NOT NULL,
  asking_cents bigint CHECK (asking_cents >= 0),
  price_type text NOT NULL,
  state text NOT NULL DEFAULT 'found' CHECK (state IN ('found', 'contacted', 'negotiating', 'waiting_for_you',
    'agreed', 'pickup_planned', 'ordered', 'paid', 'done', 'lost', 'cancelled', 'stopped')),
  -- Where it goes back to when the open question ends.
  resume_state text CHECK (resume_state IN ('found', 'contacted', 'negotiating', 'agreed', 'pickup_planned', 'ordered', 'paid')),
  -- Who drives: the AI, or the user who took over.
  driver text NOT NULL DEFAULT 'ai' CHECK (driver IN ('ai', 'user')),
  paused_at timestamptz,
  -- A dry run decides but sends nothing: its actions are kept, never sent.
  dry_run boolean NOT NULL DEFAULT false,
  agreed_cents bigint CHECK (agreed_cents > 0),
  -- The Koopregels it runs with (#76): json.Marshal of config.BuyRules.
  rules jsonb NOT NULL CHECK (jsonb_typeof(rules) = 'object'),
  -- When the agent should look next; NULL is nothing to do.
  wake_at timestamptz,
  -- A worker's claim: claim_id is its token until locked_until.
  claim_id uuid,
  locked_by text,
  locked_until timestamptz,
  -- The claim that applied its one step.
  step_claim uuid,
  -- The number of the last event, and of the last action queued.
  event_seq bigint NOT NULL DEFAULT 0 CHECK (event_seq >= 0),
  action_seq bigint NOT NULL DEFAULT 0 CHECK (action_seq >= 0),
  -- The last event that counts as something happening (not an idle notice).
  last_event_at timestamptz NOT NULL DEFAULT now(),
  -- When the one idle notice was written, for the states that aren't
  -- stopped after NegotiationIdle.
  idle_noticed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  -- When the texts were blanked, NegotiationTextRetention after finished_at,
  -- and up to which event: a later one is blanked the next time.
  texts_cleared_at timestamptz,
  texts_cleared_seq bigint,
  UNIQUE (id, user_id),
  CHECK ((state = 'waiting_for_you') = (resume_state IS NOT NULL)),
  CHECK ((state IN ('done', 'lost', 'cancelled', 'stopped')) = (finished_at IS NOT NULL)),
  CHECK (state NOT IN ('agreed', 'pickup_planned', 'ordered', 'paid') OR agreed_cents IS NOT NULL),
  CHECK ((claim_id IS NULL) = (locked_by IS NULL) AND (claim_id IS NULL) = (locked_until IS NULL)),
  CHECK (texts_cleared_at IS NULL OR finished_at IS NOT NULL),
  CHECK ((texts_cleared_at IS NULL) = (texts_cleared_seq IS NULL))
);
CREATE UNIQUE INDEX negotiations_open_idx ON negotiations (user_id, item_id) WHERE finished_at IS NULL;
-- What a worker claims next: due, or a claim that ran out.
CREATE INDEX negotiations_due_idx ON negotiations (wake_at)
  WHERE finished_at IS NULL AND paused_at IS NULL AND driver = 'ai' AND wake_at IS NOT NULL;
CREATE INDEX negotiations_claimed_idx ON negotiations (locked_until) WHERE locked_until IS NOT NULL;
-- The list of an account, newest first.
CREATE INDEX negotiations_user_idx ON negotiations (user_id, id);
CREATE INDEX negotiations_watch_idx ON negotiations (watch_id);
-- forget-seller, by seller and by listing.
CREATE INDEX negotiations_seller_idx ON negotiations (seller_id) WHERE seller_id IS NOT NULL;
CREATE INDEX negotiations_item_idx ON negotiations (item_id);
-- Retention: finished ones, and open ones nothing happened in.
CREATE INDEX negotiations_finished_idx ON negotiations (finished_at) WHERE finished_at IS NOT NULL;
CREATE INDEX negotiations_idle_idx ON negotiations (last_event_at) WHERE finished_at IS NULL;

-- A question to the user, with the step a yes applies, as data. Answered
-- once, by whichever channel is first.
CREATE TABLE approvals (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  negotiation_id uuid NOT NULL REFERENCES negotiations ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('price', 'contact', 'leave_marktplaats', 'scam', 'unclear', 'confirm', 'other')),
  spends_money boolean NOT NULL DEFAULT false,
  note text NOT NULL DEFAULT '',
  -- The proposed buyer.Step; '{}' once the texts are blanked.
  step jsonb NOT NULL CHECK (jsonb_typeof(step) = 'object'),
  -- The last event the agent read when it asked.
  seen_seq bigint NOT NULL CHECK (seen_seq >= 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'answered', 'expired', 'superseded', 'cancelled')),
  closed_at timestamptz,
  answer text CHECK (answer IN ('yes', 'no', 'instruct', 'write', 'stop')),
  answer_text text NOT NULL DEFAULT '',
  answered_by uuid REFERENCES users ON DELETE SET NULL,
  answered_via text CHECK (answered_via IN ('dashboard', 'telegram', 'mcp')),
  -- The chat or the key it came from; empty for the dashboard.
  answered_from text NOT NULL DEFAULT '',
  CHECK (expires_at > created_at),
  CHECK ((status = 'open') = (closed_at IS NULL)),
  CHECK ((status = 'answered') = (answer IS NOT NULL)),
  CHECK ((status = 'answered') = (answered_via IS NOT NULL)),
  CHECK (answer_text = '' OR answer IN ('instruct', 'write'))
);
CREATE UNIQUE INDEX approvals_open_idx ON approvals (negotiation_id) WHERE status = 'open';
-- Cascades, blanking and an account's answers.
CREATE INDEX approvals_negotiation_idx ON approvals (negotiation_id);
CREATE INDEX approvals_answered_by_idx ON approvals (answered_by) WHERE answered_by IS NOT NULL;

-- Everything that happened, in order: seq comes from negotiations.event_seq
-- in the transaction that adds the event, under the negotiation's row lock.
CREATE TABLE negotiation_events (
  negotiation_id uuid NOT NULL REFERENCES negotiations ON DELETE CASCADE,
  seq bigint NOT NULL CHECK (seq > 0),
  -- A cursor across negotiations, for what is new since a last look.
  id uuid NOT NULL UNIQUE DEFAULT uuidv7(),
  at timestamptz NOT NULL DEFAULT now(),
  kind text NOT NULL CHECK (kind IN ('message_in', 'message_out', 'bid_in', 'bid_out', 'bid_withdrawn',
    'question', 'question_closed', 'answer', 'state', 'reason', 'paused', 'resumed', 'taken_over', 'handed_back',
    'rules', 'action_failed', 'idle')),
  actor text NOT NULL CHECK (actor IN ('seller', 'ai', 'user', 'app')),
  -- A message's text, or the user's own words.
  body text NOT NULL DEFAULT '',
  amount_cents bigint CHECK (amount_cents > 0),
  state_from text,
  state_to text,
  approval_id uuid REFERENCES approvals ON DELETE SET NULL,
  -- The agent's short reason, or the app's (a code such as "idle").
  reason text NOT NULL DEFAULT '',
  -- More, per kind: a copy of the rules for "rules", the answer for "answer".
  data jsonb CHECK (data IS NULL OR jsonb_typeof(data) = 'object'),
  -- Marktplaats' ID of a message or bid, so one seen twice is stored once.
  external_id text CHECK (external_id <> ''),
  PRIMARY KEY (negotiation_id, seq),
  UNIQUE (negotiation_id, external_id),
  CHECK ((kind = 'state') = (state_to IS NOT NULL))
);
CREATE INDEX negotiation_events_approval_idx ON negotiation_events (approval_id) WHERE approval_id IS NOT NULL;

-- What still has to go to Marktplaats (#75 sends it). send_key makes each
-- one queued once; a sender claims one at a time per account.
CREATE TABLE buyer_actions (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  negotiation_id uuid NOT NULL,
  -- The negotiation's account, so the sender never sends from another one.
  user_id uuid NOT NULL,
  send_key text NOT NULL UNIQUE CHECK (send_key <> ''),
  -- The claim or the approval whose step queued it.
  step_id uuid NOT NULL,
  position integer NOT NULL CHECK (position >= 0),
  -- The order to send in, per negotiation: from negotiations.action_seq,
  -- under the negotiation's row lock, not from a clock.
  seq bigint NOT NULL CHECK (seq > 0),
  kind text NOT NULL CHECK (kind IN ('message', 'bid', 'withdraw_bid')),
  body text NOT NULL DEFAULT '',
  amount_cents bigint CHECK (amount_cents > 0),
  made_by text NOT NULL CHECK (made_by IN ('ai', 'user')),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending', 'sent', 'failed', 'cancelled', 'dry_run')),
  claim_id uuid,
  locked_by text,
  locked_until timestamptz,
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  external_id text,
  error text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  UNIQUE (negotiation_id, seq),
  FOREIGN KEY (negotiation_id, user_id) REFERENCES negotiations (id, user_id) ON DELETE CASCADE,
  CHECK ((claim_id IS NULL) = (locked_by IS NULL) AND (claim_id IS NULL) = (locked_until IS NULL)),
  CHECK ((status = 'sending') = (claim_id IS NOT NULL)),
  CHECK ((status IN ('sent', 'failed', 'cancelled', 'dry_run')) = (finished_at IS NOT NULL)),
  CHECK (kind <> 'bid' OR amount_cents IS NOT NULL)
);
-- One action of an account at a time, also when two senders race.
CREATE UNIQUE INDEX buyer_actions_sending_idx ON buyer_actions (user_id) WHERE status = 'sending';
CREATE INDEX buyer_actions_pending_idx ON buyer_actions (created_at, position) WHERE status IN ('pending', 'sending');
CREATE INDEX buyer_actions_step_idx ON buyer_actions (negotiation_id, step_id);

-- +goose Down

DROP TABLE buyer_actions;
DROP TABLE negotiation_events;
DROP TABLE approvals;
DROP TABLE negotiations;
