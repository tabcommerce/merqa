-- name: UnenrolledStores :many
SELECT s.store_id FROM public.store_identity s
WHERE NOT EXISTS (SELECT 1 FROM billing_entitlement_observations o WHERE o.state='active'
        AND o.features @> ARRAY['api_access'::text])
ORDER BY s.store_id LIMIT 50;

-- name: RecordStoreFeatures :exec
INSERT INTO billing_entitlement_observations(state, features, observed_at)
SELECT 'active', ARRAY['api_access'::text], sqlc.arg(observed_at)
FROM unnest(sqlc.arg(store_ids)::uuid[]) AS store_id
ON CONFLICT (singleton) DO UPDATE SET state='active', features=EXCLUDED.features, grace_end=NULL, observed_at=EXCLUDED.observed_at;
