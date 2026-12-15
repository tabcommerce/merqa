CREATE OR REPLACE FUNCTION commerce.guard_checkout_location_balance() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $_$
DECLARE held bigint; available bigint:=CASE WHEN TG_OP='DELETE' THEN 0 ELSE NEW.quantity END;
BEGIN
    EXECUTE format($q$SELECT coalesce(sum(n.quantity),0) FROM %1$I.checkout_attempts a
        CROSS JOIN LATERAL %1$I.checkout_named_lines(a.inventory_identity) n
        WHERE a.location_phase='held' AND n.owner_id=$1 AND n.location_id=$2$q$,TG_TABLE_SCHEMA)
        INTO held USING OLD.owner_id,OLD.location_id;
    IF held>available THEN RAISE EXCEPTION 'named stock belongs to an active checkout'; END IF;
    RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END;
END $_$;
