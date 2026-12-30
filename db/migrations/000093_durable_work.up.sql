-- Keep the discovery and claim predicates identical. Only Jobs may run
-- this read under its own grants. Posting rechecks under the order lock.
CREATE FUNCTION commerce.restock_ready(target_order bigint, target_command uuid)
RETURNS boolean LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,pg_temp AS $$
SELECT EXISTS (SELECT FROM commerce.stock_restock_pending
 WHERE order_id=target_order AND command_id=target_command)
AND commerce.valid_restock_sources(target_order)
AND NOT EXISTS(SELECT FROM commerce.store_settings WHERE inventory_locked)
AND NOT EXISTS (
    SELECT FROM commerce.stock_restock_pending x
    LEFT JOIN commerce.stock_balances b ON b.owner_id=x.owner_id AND b.location_id=x.location_id
    WHERE x.command_id=target_command AND b.owner_id IS NULL)
AND NOT EXISTS (
    SELECT FROM commerce.stock_restock_pending x LEFT JOIN commerce.order_lines l ON l.order_id=x.order_id AND l.id=x.line_id
    WHERE x.command_id=target_command
    GROUP BY l.id,l.deducted_qty,l.owner_id HAVING sum(x.quantity)>coalesce(l.deducted_qty,0)
        OR bool_or(x.owner_id IS DISTINCT FROM l.owner_id))
$$;
REVOKE ALL ON FUNCTION commerce.restock_ready(bigint,uuid) FROM PUBLIC;

-- A prior builder never attested to the complete object set. Bind the
-- attestation to a specific generation so a replacement cannot inherit it.
ALTER TABLE commerce.exit_archives ADD COLUMN verified_generation uuid,
    ADD COLUMN build_format smallint CHECK (build_format IN (2,3));

-- Jobs may project a stock change or a checkout cancellation, never supply
-- an arbitrary ledger fact, payload, timestamp, event ID or store identity.
CREATE FUNCTION commerce.publish_job_changes(topic text, resources bigint[])
RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF topic IS NULL OR topic NOT IN ('inventory.changed','order.cancelled') THEN
        RAISE EXCEPTION 'invalid job topic';
    END IF;
    IF cardinality(resources) IS NULL OR cardinality(resources)=0 OR
        NOT EXISTS (SELECT FROM public.app_event_applications WHERE topic=ANY(topics)) THEN
        RETURN;
    END IF;
    WITH ids AS (SELECT DISTINCT unnest(resources) AS id),
    changes AS MATERIALIZED (
        SELECT gen_random_uuid() AS event, i.id, v.product_id
        FROM ids i LEFT JOIN commerce.product_variants v ON topic='inventory.changed' AND v.id=i.id
        -- Only project rows written in this transaction. The event log also
        -- fences a repeated call for the same resource before commit.
        WHERE ((topic='inventory.changed' AND EXISTS (
                   SELECT FROM commerce.stock_balances b
                   WHERE b.owner_id=i.id AND b.xmin=pg_current_xact_id()::xid))
            OR (topic='order.cancelled' AND EXISTS (
                   SELECT FROM commerce.orders o WHERE o.id=i.id AND o.source='storefront'
                     AND o.order_state='cancelled' AND o.xmin=pg_current_xact_id()::xid)))
          AND NOT EXISTS (SELECT FROM public.watermill_platform_events e
              WHERE e.transaction_id=pg_current_xact_id() AND e.payload->>'type'=topic
                AND e.payload#>>'{resource,id}'=i.id::text)
        ORDER BY i.id
    )
    INSERT INTO public.watermill_platform_events(uuid,payload,metadata,transaction_id)
    SELECT event::text,jsonb_build_object('version',1,'id',event,'store_id',(SELECT store_id FROM public.store_identity),
        'time',statement_timestamp(),'type',topic,'origin','platform','resource',
        jsonb_strip_nulls(jsonb_build_object('kind',CASE topic WHEN 'inventory.changed' THEN 'product' ELSE 'order' END,
            'id',id::text,'parent_id',product_id::text))),'{}',pg_current_xact_id()
    FROM changes;
END;
$$;
REVOKE ALL ON FUNCTION commerce.publish_job_changes(text,bigint[]) FROM PUBLIC;

CREATE TRIGGER store_work AFTER INSERT ON commerce.stock_restock_pending
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON commerce.stock_balances
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER UPDATE OF inventory_locked ON commerce.store_settings
 FOR EACH ROW WHEN (OLD.inventory_locked AND NOT NEW.inventory_locked) EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT OR UPDATE OF state ON commerce.exit_archives
 FOR EACH ROW WHEN (NEW.state IN ('requested','withdrawn')) EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON commerce.privacy_erasures
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.product_feed_links
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.product_feed_reclaims
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT ON public.oneclick_unsubscribes
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
