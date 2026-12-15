-- name: CreateNativeRule :one
INSERT INTO commerce.discounts AS d (title, method, status, starts_at, ends_at, market_ids, priority, exclusive_group, combinable, cap_minor, currency, definition, expression, usage_limit, per_customer_limit)
SELECT draft.title, draft.method, draft.status, draft.starts_at, draft.ends_at, coalesce(draft.market_ids,ARRAY[]::text[]), draft.priority, draft.exclusive_group, draft.combinable, draft.cap_minor, draft.currency, draft.definition, draft.expression, draft.usage_limit, draft.per_customer_limit FROM jsonb_populate_record(NULL::commerce.discounts,sqlc.arg(draft)::jsonb) AS draft
RETURNING to_jsonb(d.*)::jsonb AS rule;

-- name: ReplaceNativeRule :one
UPDATE commerce.discounts AS d SET title = draft.title, method = draft.method, status = draft.status, starts_at = draft.starts_at, ends_at = draft.ends_at, market_ids = coalesce(draft.market_ids,ARRAY[]::text[]), priority = draft.priority, exclusive_group = draft.exclusive_group, combinable = draft.combinable, cap_minor = draft.cap_minor, currency = draft.currency, definition = draft.definition, expression = draft.expression, usage_limit = draft.usage_limit, per_customer_limit = draft.per_customer_limit, revision = d.revision + 1, updated_at = now()
FROM jsonb_populate_record(NULL::commerce.discounts,sqlc.arg(draft)::jsonb) AS draft
WHERE d.id = sqlc.arg(id) AND d.revision = sqlc.arg(revision) AND d.status <> 'archived'
RETURNING to_jsonb(d.*)::jsonb AS rule;

-- name: ArchiveNativeRule :one
UPDATE commerce.discounts AS d SET status='archived', revision=revision+1, updated_at=now()
WHERE id=$1 AND revision=$2 AND status <> 'archived' RETURNING to_jsonb(d.*)::jsonb AS rule;

-- name: GetNativeRule :one
SELECT to_jsonb(d.*)::jsonb AS rule FROM commerce.discounts d WHERE id=$1;

-- name: ListNativeRules :many
SELECT to_jsonb(d.*)::jsonb AS rule FROM commerce.discounts d
WHERE id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(page_size);

-- name: CreateCodeBatch :one
INSERT INTO commerce.discount_code_batches AS b (discount_id,total,prefix,length)
SELECT d.id,sqlc.arg(total)::integer,sqlc.arg(prefix)::text,sqlc.arg(length)::integer
FROM commerce.discounts d WHERE d.id=sqlc.arg(rule_id) AND d.status <> 'archived' AND d.method='code'
RETURNING to_jsonb(b.*)::jsonb AS batch;

-- name: ReadCodeBatch :one
SELECT to_jsonb(b.*)::jsonb AS batch FROM commerce.discount_code_batches b WHERE b.id=$1 AND b.discount_id=$2;

-- name: ListIssuedCodes :many
SELECT to_jsonb(c.*)::jsonb AS issued FROM commerce.discount_codes c WHERE discount_id=sqlc.arg(rule_id) AND id>sqlc.arg(after_id)
ORDER BY id LIMIT sqlc.arg(page_size);

-- name: AdvanceCodeRuleRevision :one
UPDATE commerce.discounts SET revision=revision+1,updated_at=now()
WHERE id=$1 AND revision=$2 AND method='code' AND status<>'archived' RETURNING revision;

-- name: IssueDiscountCode :one
INSERT INTO commerce.discount_codes AS c(discount_id,code) VALUES($1,$2) RETURNING to_jsonb(c.*)::jsonb AS issued;

-- name: RenameDiscountCode :one
UPDATE commerce.discount_codes AS c SET code=sqlc.arg(code)
WHERE c.id=sqlc.arg(id) AND c.discount_id=sqlc.arg(rule_id) AND c.archived_at IS NULL
AND NOT EXISTS (SELECT 1 FROM commerce.discount_redemptions r WHERE r.code_id=c.id)
RETURNING to_jsonb(c.*)::jsonb AS issued;

-- name: ArchiveDiscountCode :one
UPDATE commerce.discount_codes AS c SET archived_at=now()
WHERE id=$1 AND discount_id=$2 AND archived_at IS NULL RETURNING to_jsonb(c.*)::jsonb AS issued;

-- name: ListCodeBatches :many
SELECT to_jsonb(b.*)::jsonb AS batch FROM commerce.discount_code_batches b
WHERE b.discount_id=sqlc.arg(rule_id) AND b.id>sqlc.arg(after_id)
ORDER BY b.id LIMIT sqlc.arg(page_size);
