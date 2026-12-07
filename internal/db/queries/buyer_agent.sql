-- name: BuyerPause :one
-- The buyer agent's own pause; the scam check's is openai_paused_until.
SELECT buyer_paused_until, buyer_pause_reason, buyer_last_error FROM app_state;

-- name: PauseBuyer :exec
-- As PauseAI: a pause only gets longer, a budget pause replaces a plain
-- failure's even when it ends a little earlier, and a plain failure never
-- replaces a budget pause while it runs.
UPDATE app_state SET buyer_paused_until = @paused_until, buyer_pause_reason = @reason, buyer_last_error = @last_error
WHERE buyer_paused_until IS NULL OR buyer_paused_until <= @now::timestamptz
  OR (@reason::text <> 'error' AND buyer_pause_reason = 'error')
  OR (buyer_paused_until < @paused_until AND NOT (@reason::text = 'error' AND buyer_pause_reason NOT IN ('', 'error')));

-- name: ClearBuyerPause :exec
-- After a good call: ends a pause that has run out.
UPDATE app_state SET buyer_paused_until = NULL, buyer_pause_reason = '', buyer_last_error = ''
WHERE (buyer_paused_until IS NULL OR buyer_paused_until <= @now)
  AND (buyer_paused_until IS NOT NULL OR buyer_last_error <> '' OR buyer_pause_reason <> '');

-- name: EndBuyerBudgetPause :exec
-- At start-up, when the budget has room again.
UPDATE app_state SET buyer_paused_until = NULL, buyer_pause_reason = '', buyer_last_error = ''
WHERE buyer_pause_reason = 'budget';

-- name: AddNegotiationUsage :one
-- Adds what one paid call cost, without a claim: a call that was paid for
-- counts also when the claim was lost meanwhile. failed counts a failure in a
-- row; a good step (failed false, step true) resets it, and so does reset:
-- the user was asked after too many failures, and the agent tries again.
UPDATE negotiations SET
  ai_calls = ai_calls + @calls::integer,
  ai_cost_micro_usd = ai_cost_micro_usd + @cost_micro_usd::bigint,
  ai_steps = ai_steps + CASE WHEN @step::boolean THEN 1 ELSE 0 END,
  ai_errors = CASE WHEN @failed::boolean THEN ai_errors + 1 WHEN @step::boolean OR @reset::boolean THEN 0 ELSE ai_errors END
WHERE id = @id
RETURNING ai_calls, ai_steps, ai_errors, ai_cost_micro_usd;

-- name: NegotiationAIUsage :one
SELECT ai_calls, ai_steps, ai_errors, ai_cost_micro_usd FROM negotiations WHERE id = @id;

-- name: ResetNegotiationErrors :exec
-- The unclear question after too many failures is stored: the agent tries
-- again after the answer (#78).
UPDATE negotiations SET ai_errors = 0 WHERE id = @id;
