-- Disabling checkout for a payment generation used to be final: the only way
-- back was to revoke the grant and connect the account again. The owner's
-- switch is now reversible while the grant is live. What stays one-way:
-- an ended (revoked or refused) generation is never selected again, and a
-- generation the owner has chosen once never reads as unselected again.
CREATE OR REPLACE FUNCTION commerce.fence_checkout_grant_selection() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
BEGIN
    IF NEW.ended IS NOT NULL THEN NEW.checkout_selection := 'disabled'; END IF;
    IF OLD.ended IS NOT NULL AND NEW.checkout_selection<>'disabled' THEN
        RAISE EXCEPTION 'an ended checkout generation stays disabled';
    END IF;
    IF OLD.checkout_selection<>'unselected' AND NEW.checkout_selection='unselected' THEN
        RAISE EXCEPTION 'a chosen checkout generation is disabled, not unselected';
    END IF;
    RETURN NEW;
END $$;
