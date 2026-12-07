-- The question form on the homepage ("Nog vragen?"): a visitor's message goes
-- out through the outbox to the site's own address (CONTACT_EMAIL), with the
-- visitor's address as its Reply-To, so we answer from our own inbox.
--
-- The previous build still runs on this: it adds a kind, a nullable column and
-- a column with a default, and loosens the owner rule. It sends a waiting
-- contact email without its Reply-To, and leaves reply_to in the row once
-- sent, until the row goes after 30 days.

-- +goose Up

-- Where answers to this email go, instead of MAIL_REPLY_TO. Emptied with the
-- subject and bodies once the email is sent or given up, so no visitor's
-- address stays behind.
ALTER TABLE emails ADD COLUMN reply_to citext CHECK (length(reply_to) BETWEEN 3 AND 254);

-- A contact email belongs to nobody: it goes to the site's own address, and
-- the visitor has no account or sign-up.
ALTER TABLE emails DROP CONSTRAINT emails_owner_check;
ALTER TABLE emails ADD CONSTRAINT emails_owner_check CHECK (
  (user_id IS NULL) <> (signup_id IS NULL)
  OR (kind = 'contact' AND user_id IS NULL AND signup_id IS NULL));

ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists', 'contact'));

-- Messages from one client IP in the hour from contacts_since, like resets.
ALTER TABLE login_attempts
  ADD COLUMN contacts integer NOT NULL DEFAULT 0 CHECK (contacts >= 0),
  ADD COLUMN contacts_since timestamptz;

-- +goose Down

ALTER TABLE login_attempts DROP COLUMN contacts_since, DROP COLUMN contacts;
DELETE FROM emails WHERE kind = 'contact' OR (user_id IS NULL AND signup_id IS NULL);
ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists'));
ALTER TABLE emails DROP CONSTRAINT emails_owner_check;
ALTER TABLE emails ADD CONSTRAINT emails_owner_check CHECK ((user_id IS NULL) <> (signup_id IS NULL));
ALTER TABLE emails DROP COLUMN reply_to;
