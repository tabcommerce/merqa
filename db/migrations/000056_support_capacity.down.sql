-- A fixed 90-day reader must not reveal expired text or discard retained history.
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM commerce.support_messages
        WHERE (created_at > now()-interval '90 days') IS DISTINCT FROM
              (created_at > (SELECT commerce.support_cutoff(now())))
    ) OR EXISTS (
        SELECT FROM commerce.support_conversations
        WHERE (last_at > now()-interval '90 days') IS DISTINCT FROM
              (last_at > (SELECT commerce.support_cutoff(now())))
    ) THEN
        RAISE EXCEPTION 'Cannot restore fixed support retention while visibility differs';
    END IF;
END;
$$;
DROP INDEX commerce.support_han;
DROP FUNCTION commerce.support_bigrams(text);
DROP FUNCTION commerce.support_cutoff(timestamptz);
DROP TABLE commerce.support_usage, commerce.support_capacity_receipts, commerce.support_capacity;
