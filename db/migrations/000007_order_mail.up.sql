ALTER TABLE public.notification_deliveries ADD COLUMN refund_id bigint NOT NULL DEFAULT 0;
CREATE INDEX notification_confirmation_sent ON public.notification_deliveries(order_id)
 WHERE template='customer_processing_order' AND accepted_at IS NOT NULL AND NOT test;

CREATE OR REPLACE FUNCTION commerce.publish_native_order(topic text, order_id bigint, event uuid, occurred timestamp with time zone, publication text) RETURNS void
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog'
    AS $$
DECLARE
    purchase record;
    recipient text;
    envelope jsonb;
    admitted boolean := false;
    first_decision boolean := true;
    bus_topic text := topic;
BEGIN
    IF publication NOT IN ('native','ledger','klaviyo') THEN RAISE EXCEPTION 'unsupported publication'; END IF;
    IF topic NOT IN ('order.created','order.paid','order.fulfilled') THEN RAISE EXCEPTION 'unsupported native order event'; END IF;
    SELECT o.checkout_id,o.customer_id,o.checkout_marketing_until,o.number,o.total_amount,o.currency INTO purchase
    FROM commerce.orders o WHERE o.id=order_id;
    IF publication <> 'native' AND purchase.checkout_id IS NOT NULL AND topic IN ('order.created','order.paid') THEN
        INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
            VALUES(order_id,event,'publish.'||topic,'completed','{}') ON CONFLICT DO NOTHING;
        first_decision := FOUND;
    END IF;

    -- Serialize with disconnect and withdrawal. Only the identity goes on the shared bus.
    PERFORM pg_advisory_xact_lock_shared(hashtextextended('klaviyo_settings',0));
    IF first_decision AND purchase.customer_id IS NOT NULL AND (purchase.checkout_id IS NULL OR purchase.checkout_marketing_until > statement_timestamp())
       AND EXISTS(SELECT FROM public.klaviyo_settings WHERE enabled) THEN
        SELECT c.email INTO recipient FROM commerce.customers c WHERE c.id=purchase.customer_id
          AND c.email IS NOT NULL AND c.email <> '' AND (c.accepts_marketing OR EXISTS(
            SELECT FROM public.marketing_subscriptions s WHERE s.customer_id=c.id AND s.email=lower(btrim(c.email))
              AND s.confirmed_at IS NOT NULL)) FOR SHARE OF c;
    END IF;
    IF recipient IS NOT NULL THEN
        INSERT INTO public.klaviyo_deliveries(event_id,customer_id,kind,payload)
            VALUES(event::text,purchase.customer_id,topic,jsonb_build_object('email',recipient,'order_id',order_id,
                'occurred_at',occurred,'number',purchase.number,'total',purchase.total_amount::text,'currency',purchase.currency));
        admitted := true;
    END IF;
    -- Online checkout can commit before Payments has its authoritative fact.
    -- Wake Jobs for its accepted row now. Only the ledger emits the public order event.
    IF publication = 'klaviyo' THEN
        IF NOT admitted THEN RETURN; END IF;
        bus_topic := 'klaviyo.delivery_requested';
    END IF;
    IF publication = 'ledger' OR (publication = 'native' AND topic IN ('order.created','order.paid')) OR admitted OR EXISTS(SELECT FROM public.app_event_applications WHERE topic=ANY(topics)) THEN
        envelope := jsonb_build_object('version',1,'id',event,'store_id',(SELECT store_id FROM public.store_identity),
            'time',occurred,'type',bus_topic,'origin','platform','klaviyo_evaluated',true,
            'resource',jsonb_build_object('kind','order','id',order_id::text));
        INSERT INTO public.watermill_platform_events(uuid,payload,metadata,transaction_id)
            VALUES(event::text,envelope,'{}',pg_current_xact_id());
    END IF;
END;
$$;
