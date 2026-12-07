-- The question form on the homepage ("Nog vragen?"): a visitor's message goes
-- to the site's own address, with the visitor's address as its Reply-To.

-- name: CountContactRequest :one
-- Counts a message from an IP and returns how many it sent in the hour since
-- the first of them; an hour later the count starts again.
INSERT INTO login_attempts AS a (ip, contacts, contacts_since, updated_at) VALUES (@ip, 1, @now, @now)
ON CONFLICT (ip) DO UPDATE SET
  contacts = CASE WHEN a.contacts_since IS NULL OR a.contacts_since <= @window_start THEN 1 ELSE a.contacts + 1 END,
  contacts_since = CASE WHEN a.contacts_since IS NULL OR a.contacts_since <= @window_start THEN excluded.contacts_since ELSE a.contacts_since END,
  updated_at = excluded.updated_at
RETURNING contacts;

-- name: CountContactEmailsSince :one
-- How many messages the form queued since @since, from every IP together.
SELECT count(*) FROM emails WHERE kind = 'contact' AND created_at > @since;

-- name: QueueContactEmail :one
-- A contact email has no owner: no account or sign-up goes with it.
INSERT INTO emails (address, reply_to, kind, subject, text_body, html_body, created_at, expires_at, next_attempt_at)
VALUES (@address, @reply_to, 'contact', @subject, @text_body, @html_body, @created_at, @expires_at, @created_at)
RETURNING id;
