-- name: LockGoogleOfferRules :exec
-- Short rule and report writes only; no Bridge request runs while this transaction lock is held.
SELECT pg_advisory_xact_lock(704132011, hashtext((SELECT store_id FROM public.store_identity)::uuid::text));

-- name: SaveGoogleOfferReport :exec
INSERT INTO feed_id_reports(report) VALUES($1)
ON CONFLICT(singleton) DO UPDATE SET report=EXCLUDED.report;

-- name: GetGoogleOfferReport :one
SELECT report FROM feed_id_reports;

-- name: ListFeedIDRules :many
SELECT * FROM feed_id_rules  ORDER BY destination;

-- name: WriteFeedIDRule :exec
INSERT INTO feed_id_rules(destination,base,prefix,suffix,meta_key,inherit,fallback_prefix,plugin,evidence,choice,merchant_selected,imported_rule,imported_plugin)
VALUES(@destination,@base,@prefix,@suffix,@meta_key,@inherit,@fallback_prefix,@plugin,@evidence,@choice,@merchant_selected,@imported_rule,@imported_plugin)
ON CONFLICT(destination) DO UPDATE SET base=excluded.base,prefix=excluded.prefix,suffix=excluded.suffix,meta_key=excluded.meta_key,
 inherit=excluded.inherit,fallback_prefix=excluded.fallback_prefix,plugin=excluded.plugin,evidence=excluded.evidence,choice=excluded.choice,
 merchant_selected=excluded.merchant_selected,imported_rule=excluded.imported_rule,imported_plugin=excluded.imported_plugin,
 revision=feed_id_rules.revision + CASE WHEN @merchant_action::boolean OR (feed_id_rules.base,feed_id_rules.prefix,feed_id_rules.suffix,feed_id_rules.meta_key,feed_id_rules.inherit,feed_id_rules.fallback_prefix,feed_id_rules.choice,feed_id_rules.merchant_selected)
 IS DISTINCT FROM (excluded.base,excluded.prefix,excluded.suffix,excluded.meta_key,excluded.inherit,excluded.fallback_prefix,excluded.choice,excluded.merchant_selected) THEN 1 ELSE 0 END,applied_at=clock_timestamp()
WHERE @merchant_action::boolean OR (feed_id_rules.base,feed_id_rules.prefix,feed_id_rules.suffix,feed_id_rules.meta_key,feed_id_rules.inherit,feed_id_rules.fallback_prefix,feed_id_rules.choice,feed_id_rules.merchant_selected,feed_id_rules.imported_rule,feed_id_rules.imported_plugin)
 IS DISTINCT FROM (excluded.base,excluded.prefix,excluded.suffix,excluded.meta_key,excluded.inherit,excluded.fallback_prefix,excluded.choice,excluded.merchant_selected,excluded.imported_rule,excluded.imported_plugin);
