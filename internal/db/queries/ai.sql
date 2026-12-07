-- name: AIKey :one
SELECT api_key_sealed, key_hint, saved_at FROM ai_credentials;

-- name: AIKeyForUpdate :one
-- The key, locked while it's sealed again with a new app key.
SELECT api_key_sealed FROM ai_credentials FOR UPDATE;

-- name: SaveAIKey :exec
INSERT INTO ai_credentials (api_key_sealed, api_key_scraper_sealed, key_hint, saved_at)
VALUES (@api_key_sealed, @api_key_scraper_sealed, @key_hint, @saved_at)
ON CONFLICT (id) DO UPDATE SET
  api_key_sealed = excluded.api_key_sealed, api_key_scraper_sealed = excluded.api_key_scraper_sealed,
  key_hint = excluded.key_hint, saved_at = excluded.saved_at;

-- name: ScraperAIKey :one
-- The scrapers' copy of the key, sealed with their own key (#137): the only
-- column of the table their login may read. NULL until the app wrote it.
SELECT api_key_scraper_sealed FROM ai_credentials;

-- name: AIKeysForUpdate :one
-- Both copies, locked while the app brings the scrapers' copy in line.
SELECT api_key_sealed, api_key_scraper_sealed FROM ai_credentials FOR UPDATE;

-- name: SetAIKeyScraperSealed :exec
UPDATE ai_credentials SET api_key_scraper_sealed = @api_key_scraper_sealed;

-- name: SetAIKeySealed :exec
UPDATE ai_credentials SET api_key_sealed = @api_key_sealed;

-- name: DeleteAIKey :exec
DELETE FROM ai_credentials;

-- name: ReserveAI :execrows
-- Sets amount aside for one call, unless the day's cost and reservations would
-- then pass the budget: then no row changes. The row lock makes this one step
-- for every scraper.
INSERT INTO ai_usage (purpose, day, reserved_micro_usd) VALUES (@purpose, @day, @amount)
ON CONFLICT (purpose, day) DO UPDATE SET reserved_micro_usd = ai_usage.reserved_micro_usd + excluded.reserved_micro_usd
WHERE ai_usage.cost_micro_usd + ai_usage.reserved_micro_usd + excluded.reserved_micro_usd <= @budget::bigint;

-- name: SettleAI :exec
-- Ends a reservation on its own day and adds what the call used.
UPDATE ai_usage SET
  reserved_micro_usd = greatest(reserved_micro_usd - @reserved::bigint, 0),
  cost_micro_usd = cost_micro_usd + @cost::bigint,
  calls = calls + @calls::bigint,
  input_tokens = input_tokens + @input_tokens::bigint,
  output_tokens = output_tokens + @output_tokens::bigint
WHERE purpose = @purpose AND day = @day;

-- name: AIUsage :one
-- What a purpose spent and reserved from first to last, both days included.
SELECT coalesce(sum(calls), 0)::bigint AS calls,
  coalesce(sum(input_tokens), 0)::bigint AS input_tokens,
  coalesce(sum(output_tokens), 0)::bigint AS output_tokens,
  coalesce(sum(cost_micro_usd), 0)::bigint AS cost_micro_usd,
  coalesce(sum(reserved_micro_usd), 0)::bigint AS reserved_micro_usd
FROM ai_usage WHERE purpose = @purpose AND day BETWEEN @first::date AND @last::date;

-- name: AIPause :one
-- The API check's pause; the ChatGPT build has its own (ai_paused_until).
SELECT openai_paused_until, openai_pause_reason, openai_last_error FROM app_state;

-- name: PauseAI :exec
-- A failure only lengthens a pause: a check that was still running and fails
-- later can't turn a pause until midnight into 15 minutes. A budget, limit or
-- key pause replaces a plain failure's pause even when it ends a little
-- earlier, so that reason gets its notice; a plain failure never replaces one
-- of those while it runs, also not one that ends at midnight a minute from now.
UPDATE app_state SET openai_paused_until = @paused_until, openai_pause_reason = @reason, openai_last_error = @last_error
WHERE openai_paused_until IS NULL OR openai_paused_until <= @now::timestamptz
  OR (@reason::text <> 'error' AND openai_pause_reason = 'error')
  -- A refused key or OpenAI's limit counts for the buyer too (#78): it
  -- replaces the scam check's own budget pause, which the buyer doesn't read.
  OR (@reason::text IN ('bad_key', 'spend_limit') AND openai_pause_reason = 'budget' AND openai_paused_until <= @paused_until)
  OR (openai_paused_until < @paused_until AND NOT (@reason::text = 'error' AND openai_pause_reason NOT IN ('', 'error')));

-- name: ClearAIPause :exec
-- After a good check: ends a pause that has run out.
UPDATE app_state SET openai_paused_until = NULL, openai_pause_reason = '', openai_last_error = ''
WHERE (openai_paused_until IS NULL OR openai_paused_until <= @now)
  AND (openai_paused_until IS NOT NULL OR openai_last_error <> '' OR openai_pause_reason <> '');

-- name: ResumeAI :exec
-- Ends a pause now, after a new key or model, unless it is for the budget.
UPDATE app_state SET openai_paused_until = NULL, openai_pause_reason = '', openai_last_error = ''
WHERE openai_pause_reason <> 'budget';

-- name: EndBudgetPause :exec
UPDATE app_state SET openai_paused_until = NULL, openai_pause_reason = '', openai_last_error = ''
WHERE openai_pause_reason = 'budget';

-- name: AIModel :one
-- The model an admin chose for the API check; empty for none.
SELECT openai_model FROM app_state;

-- name: SetAIModel :exec
UPDATE app_state SET openai_model = @openai_model;
