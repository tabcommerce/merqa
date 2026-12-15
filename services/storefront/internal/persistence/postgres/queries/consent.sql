-- name: CountConsentInteraction :execrows
WITH admitted AS (
    INSERT INTO consent_minute_budget(window_start, used)
    VALUES (date_trunc('minute', statement_timestamp()), 1)
    ON CONFLICT (singleton) DO UPDATE
    SET used=CASE WHEN consent_minute_budget.window_start < EXCLUDED.window_start THEN 1 ELSE consent_minute_budget.used+1 END,
        window_start=greatest(consent_minute_budget.window_start, EXCLUDED.window_start)
    WHERE consent_minute_budget.window_start < EXCLUDED.window_start OR consent_minute_budget.used < 2400
    RETURNING singleton
)
INSERT INTO consent_daily (market, day, shown, accepted, rejected)
SELECT @market, (now() AT TIME ZONE 'UTC')::date,
    (@event::text = 'shown')::int, (@event::text = 'accepted')::int, (@event::text = 'rejected')::int FROM admitted
ON CONFLICT (day, market) DO UPDATE
SET shown = consent_daily.shown + EXCLUDED.shown,
    accepted = consent_daily.accepted + EXCLUDED.accepted,
    rejected = consent_daily.rejected + EXCLUDED.rejected;
