CREATE OR REPLACE FUNCTION commerce.fence_checkout_grant_selection() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF OLD.checkout_selection='disabled' AND NEW.checkout_selection<>'disabled' THEN
        RAISE EXCEPTION 'checkout generation already disabled';
    END IF;
    IF NEW.ended IS NOT NULL THEN NEW.checkout_selection := 'disabled'; END IF;
    IF OLD.checkout_selection='selected' AND NEW.checkout_selection='unselected' THEN
        RAISE EXCEPTION 'disabling a checkout generation requires a tombstone';
    END IF;
    RETURN NEW;
END $$;
