-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- The order owns the exchange rate and both currency scales. Amounts on
-- components are decimals in the transaction currency unless named *_minor.
-- An absent accounting scale is evidence of an unknown basis, even at FX 1.
CREATE FUNCTION commerce.shop_minor(amount numeric, places integer, rate text)
RETURNS bigint LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE
SET search_path=pg_catalog AS $$
DECLARE
    denominator numeric := rate::numeric;
BEGIN
    IF denominator <= 0 OR places NOT BETWEEN -6 AND 6 THEN
        RAISE EXCEPTION 'invalid frozen conversion' USING ERRCODE='23514';
    END IF;
    -- Integer division avoids rounding twice just below a half-unit tie.
    RETURN sign(amount) * div(2*abs(amount)*power(10::numeric,places)+denominator,2*denominator);
END $$;

ALTER TABLE commerce.orders
 ADD COLUMN shop_subtotal_minor bigint,
 ADD COLUMN shop_discount_minor bigint,
 ADD COLUMN shop_discount_tax_minor bigint,
 ADD COLUMN shop_shipping_minor bigint,
 ADD COLUMN shop_shipping_tax_minor bigint,
 ADD COLUMN shop_tax_minor bigint,
 ADD COLUMN shop_refunded_minor bigint;
ALTER TABLE commerce.order_lines
 ADD COLUMN shop_unit_price_minor bigint,
 ADD COLUMN shop_subtotal_net_minor bigint,
 ADD COLUMN shop_total_net_minor bigint,
 ADD COLUMN shop_subtotal_tax_minor bigint,
 ADD COLUMN shop_total_tax_minor bigint;
ALTER TABLE commerce.order_shipping_lines
 ADD COLUMN shop_amount_minor bigint,
 ADD COLUMN shop_tax_minor bigint;
ALTER TABLE commerce.order_discounts
 ADD COLUMN shop_discount_minor bigint,
 ADD COLUMN shop_discount_tax_minor bigint;
ALTER TABLE commerce.order_discount_allocations
 ADD COLUMN shop_amount_minor bigint,
 ADD COLUMN shop_refunded_minor bigint;
ALTER TABLE commerce.order_refunds
 ADD COLUMN shop_amount_minor bigint,
 ADD COLUMN shop_tax_minor bigint;
ALTER TABLE commerce.order_refund_allocations
 ADD COLUMN shop_net_minor bigint,
 ADD COLUMN shop_tax_minor bigint;

-- Only rows with the order's own accounting evidence can be converted.
-- Refuse contradictions with a previously frozen total.
DO $$
BEGIN
 IF EXISTS (SELECT FROM commerce.orders o WHERE o.shop_total_minor IS NOT NULL
    AND o.shop_total_minor IS DISTINCT FROM commerce.shop_minor(o.total_amount,o.shop_price_decimals,o.exchange_rate)) THEN
    RAISE EXCEPTION 'inconsistent frozen order total' USING ERRCODE='23514';
 END IF;
END $$;

UPDATE commerce.orders SET
 shop_total_minor=commerce.shop_minor(total_amount,shop_price_decimals,exchange_rate),
 shop_subtotal_minor=commerce.shop_minor(subtotal_amount,shop_price_decimals,exchange_rate),
 shop_discount_minor=commerce.shop_minor(discount_total,shop_price_decimals,exchange_rate),
 shop_discount_tax_minor=commerce.shop_minor(discount_tax,shop_price_decimals,exchange_rate),
 shop_shipping_minor=commerce.shop_minor(shipping_total,shop_price_decimals,exchange_rate),
 shop_shipping_tax_minor=commerce.shop_minor(shipping_tax,shop_price_decimals,exchange_rate),
 shop_tax_minor=commerce.shop_minor(tax_total,shop_price_decimals,exchange_rate),
 shop_refunded_minor=commerce.shop_minor(refunded_total,shop_price_decimals,exchange_rate)
WHERE shop_currency IS NOT NULL;

UPDATE commerce.order_lines l SET
 shop_unit_price_minor=commerce.shop_minor(l.unit_price,o.shop_price_decimals,o.exchange_rate),
 shop_subtotal_net_minor=commerce.shop_minor(l.subtotal_net,o.shop_price_decimals,o.exchange_rate),
 shop_total_net_minor=commerce.shop_minor(l.total_net,o.shop_price_decimals,o.exchange_rate),
 shop_subtotal_tax_minor=commerce.shop_minor(l.subtotal_tax,o.shop_price_decimals,o.exchange_rate),
 shop_total_tax_minor=commerce.shop_minor(l.total_tax,o.shop_price_decimals,o.exchange_rate)
FROM commerce.orders o WHERE o.id=l.order_id AND o.shop_currency IS NOT NULL;

UPDATE commerce.order_shipping_lines s SET
 shop_amount_minor=commerce.shop_minor(s.amount,o.shop_price_decimals,o.exchange_rate),
 shop_tax_minor=commerce.shop_minor(s.tax,o.shop_price_decimals,o.exchange_rate)
FROM commerce.orders o WHERE o.id=s.order_id AND o.shop_currency IS NOT NULL;

UPDATE commerce.order_discounts d SET
 shop_discount_minor=commerce.shop_minor(d.discount_amount,o.shop_price_decimals,o.exchange_rate),
 shop_discount_tax_minor=commerce.shop_minor(d.discount_tax,o.shop_price_decimals,o.exchange_rate)
FROM commerce.orders o WHERE o.id=d.order_id AND o.shop_currency IS NOT NULL;

UPDATE commerce.order_discount_allocations a SET
 shop_amount_minor=commerce.shop_minor(a.amount_minor,o.shop_price_decimals-o.price_decimals,o.exchange_rate),
 shop_refunded_minor=commerce.shop_minor(a.refunded_minor,o.shop_price_decimals-o.price_decimals,o.exchange_rate)
FROM commerce.order_lines l JOIN commerce.orders o ON o.id=l.order_id
WHERE l.id=a.order_line_id AND o.shop_currency IS NOT NULL;

-- IDs follow posting order under the original order lock. The business date
-- may be backdated and must never change the residual on another posting.
WITH history AS (
 SELECT r.id,r.amount,r.tax_amount,o.shop_price_decimals d,o.exchange_rate rate,
        sum(r.amount) OVER w AS gross,sum(r.tax_amount) OVER w AS tax
 FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
 WHERE o.shop_currency IS NOT NULL
 WINDOW w AS (PARTITION BY r.order_id ORDER BY r.id ROWS UNBOUNDED PRECEDING)
)
UPDATE commerce.order_refunds r SET
 shop_amount_minor=commerce.shop_minor(h.gross,h.d,h.rate)-commerce.shop_minor(h.gross-h.amount,h.d,h.rate),
 shop_tax_minor=commerce.shop_minor(h.tax,h.d,h.rate)-commerce.shop_minor(h.tax-h.tax_amount,h.d,h.rate)
FROM history h WHERE r.id=h.id;

WITH history AS (
 SELECT a.id,a.net,a.tax,o.shop_price_decimals d,o.exchange_rate rate,
        sum(a.net) OVER w AS net_to_date,sum(a.tax) OVER w AS tax_to_date
 FROM commerce.order_refund_allocations a JOIN commerce.orders o ON o.id=a.order_id
 WHERE o.shop_currency IS NOT NULL
 WINDOW w AS (PARTITION BY a.order_id,a.line_id,a.shipping_id ORDER BY a.id ROWS UNBOUNDED PRECEDING)
)
UPDATE commerce.order_refund_allocations a SET
 shop_net_minor=commerce.shop_minor(h.net_to_date,h.d,h.rate)-commerce.shop_minor(h.net_to_date-h.net,h.d,h.rate),
 shop_tax_minor=commerce.shop_minor(h.tax_to_date,h.d,h.rate)-commerce.shop_minor(h.tax_to_date-h.tax,h.d,h.rate)
FROM history h WHERE a.id=h.id;

CREATE FUNCTION commerce.freeze_order_money() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
DECLARE
 d integer := NEW.shop_price_decimals;
 rate text := NEW.exchange_rate;
 total bigint;
BEGIN
 IF TG_OP='UPDATE' AND OLD.order_state IS DISTINCT FROM 'checkout-draft'
    AND (OLD.shop_currency IS NOT NULL OR NEW.shop_currency IS NOT NULL)
    AND (OLD.currency,OLD.price_decimals,OLD.shop_currency,OLD.shop_price_decimals,OLD.exchange_rate)
        IS DISTINCT FROM (NEW.currency,NEW.price_decimals,NEW.shop_currency,NEW.shop_price_decimals,NEW.exchange_rate) THEN
    RAISE EXCEPTION 'order conversion is frozen' USING ERRCODE='23514';
 END IF;
 total := commerce.shop_minor(NEW.total_amount,d,rate);
 IF (TG_OP='INSERT' OR NEW.shop_total_minor IS DISTINCT FROM OLD.shop_total_minor)
    AND NEW.shop_total_minor IS NOT NULL AND NEW.shop_total_minor IS DISTINCT FROM total THEN
    RAISE EXCEPTION 'inconsistent frozen order total' USING ERRCODE='23514';
 END IF;
 NEW.shop_total_minor := total;
 NEW.shop_subtotal_minor := commerce.shop_minor(NEW.subtotal_amount,d,rate);
 NEW.shop_discount_minor := commerce.shop_minor(NEW.discount_total,d,rate);
 NEW.shop_discount_tax_minor := commerce.shop_minor(NEW.discount_tax,d,rate);
 NEW.shop_shipping_minor := commerce.shop_minor(NEW.shipping_total,d,rate);
 NEW.shop_shipping_tax_minor := commerce.shop_minor(NEW.shipping_tax,d,rate);
 NEW.shop_tax_minor := commerce.shop_minor(NEW.tax_total,d,rate);
 NEW.shop_refunded_minor := commerce.shop_minor(NEW.refunded_total,d,rate);
 RETURN NEW;
END $$;

CREATE FUNCTION commerce.freeze_component_money() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
DECLARE
 d integer;
 rate text;
BEGIN
 IF TG_TABLE_NAME='order_discount_allocations' THEN
    SELECT o.shop_price_decimals-o.price_decimals,o.exchange_rate INTO STRICT d,rate
    FROM commerce.order_lines l JOIN commerce.orders o ON o.id=l.order_id WHERE l.id=NEW.order_line_id;
    NEW.shop_amount_minor := commerce.shop_minor(NEW.amount_minor,d,rate);
    NEW.shop_refunded_minor := commerce.shop_minor(NEW.refunded_minor,d,rate);
    RETURN NEW;
 END IF;

 SELECT o.shop_price_decimals,o.exchange_rate INTO STRICT d,rate FROM commerce.orders o WHERE o.id=NEW.order_id;
 CASE TG_TABLE_NAME
 WHEN 'order_lines' THEN
    NEW.shop_unit_price_minor := commerce.shop_minor(NEW.unit_price,d,rate);
    NEW.shop_subtotal_net_minor := commerce.shop_minor(NEW.subtotal_net,d,rate);
    NEW.shop_total_net_minor := commerce.shop_minor(NEW.total_net,d,rate);
    NEW.shop_subtotal_tax_minor := commerce.shop_minor(NEW.subtotal_tax,d,rate);
    NEW.shop_total_tax_minor := commerce.shop_minor(NEW.total_tax,d,rate);
 WHEN 'order_shipping_lines' THEN
    NEW.shop_amount_minor := commerce.shop_minor(NEW.amount,d,rate);
    NEW.shop_tax_minor := commerce.shop_minor(NEW.tax,d,rate);
 WHEN 'order_discounts' THEN
    NEW.shop_discount_minor := commerce.shop_minor(NEW.discount_amount,d,rate);
    NEW.shop_discount_tax_minor := commerce.shop_minor(NEW.discount_tax,d,rate);
 END CASE;
 RETURN NEW;
END $$;

CREATE FUNCTION commerce.post_refund_money() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
DECLARE
 d integer;
 rate text;
 prior numeric;
 prior_tax numeric;
BEGIN
 IF TG_OP='UPDATE' THEN
    RAISE EXCEPTION 'posted refund money is immutable' USING ERRCODE='23514';
 END IF;
 SELECT o.shop_price_decimals,o.exchange_rate INTO STRICT d,rate
 FROM commerce.orders o WHERE o.id=NEW.order_id FOR NO KEY UPDATE;
 IF TG_TABLE_NAME='order_refunds' THEN
    SELECT coalesce(sum(r.amount),0),coalesce(sum(r.tax_amount),0) INTO prior,prior_tax
    FROM commerce.order_refunds r WHERE r.order_id=NEW.order_id;
    NEW.shop_amount_minor := commerce.shop_minor(prior+NEW.amount,d,rate)-commerce.shop_minor(prior,d,rate);
    NEW.shop_tax_minor := commerce.shop_minor(prior_tax+NEW.tax_amount,d,rate)-commerce.shop_minor(prior_tax,d,rate);
 ELSE
    SELECT coalesce(sum(a.net),0),coalesce(sum(a.tax),0) INTO prior,prior_tax
    FROM commerce.order_refund_allocations a
    WHERE a.order_id=NEW.order_id AND (a.line_id=NEW.line_id OR a.shipping_id=NEW.shipping_id);
    NEW.shop_net_minor := commerce.shop_minor(prior+NEW.net,d,rate)-commerce.shop_minor(prior,d,rate);
    NEW.shop_tax_minor := commerce.shop_minor(prior_tax+NEW.tax,d,rate)-commerce.shop_minor(prior_tax,d,rate);
 END IF;
 RETURN NEW;
END $$;

REVOKE ALL ON FUNCTION commerce.freeze_order_money(),commerce.freeze_component_money(),commerce.post_refund_money() FROM PUBLIC;
CREATE TRIGGER freeze_order_money BEFORE INSERT OR UPDATE OF currency,price_decimals,shop_currency,shop_price_decimals,
 exchange_rate,total_amount,subtotal_amount,discount_total,discount_tax,shipping_total,shipping_tax,tax_total,refunded_total,
 shop_total_minor,shop_subtotal_minor,shop_discount_minor,shop_discount_tax_minor,shop_shipping_minor,shop_shipping_tax_minor,shop_tax_minor,shop_refunded_minor
 ON commerce.orders FOR EACH ROW EXECUTE FUNCTION commerce.freeze_order_money();
CREATE TRIGGER freeze_component_money BEFORE INSERT OR UPDATE OF order_id,unit_price,subtotal_net,total_net,subtotal_tax,total_tax,
 shop_unit_price_minor,shop_subtotal_net_minor,shop_total_net_minor,shop_subtotal_tax_minor,shop_total_tax_minor
 ON commerce.order_lines FOR EACH ROW EXECUTE FUNCTION commerce.freeze_component_money();
CREATE TRIGGER freeze_component_money BEFORE INSERT OR UPDATE OF order_id,amount,tax,shop_amount_minor,shop_tax_minor
 ON commerce.order_shipping_lines FOR EACH ROW EXECUTE FUNCTION commerce.freeze_component_money();
CREATE TRIGGER freeze_component_money BEFORE INSERT OR UPDATE OF order_id,discount_amount,discount_tax,shop_discount_minor,shop_discount_tax_minor
 ON commerce.order_discounts FOR EACH ROW EXECUTE FUNCTION commerce.freeze_component_money();
CREATE TRIGGER freeze_component_money BEFORE INSERT OR UPDATE OF order_line_id,amount_minor,refunded_minor,shop_amount_minor,shop_refunded_minor
 ON commerce.order_discount_allocations FOR EACH ROW EXECUTE FUNCTION commerce.freeze_component_money();
CREATE TRIGGER post_refund_money BEFORE INSERT OR UPDATE OF id,order_id,amount,tax_amount,shop_amount_minor,shop_tax_minor
 ON commerce.order_refunds FOR EACH ROW EXECUTE FUNCTION commerce.post_refund_money();
CREATE TRIGGER post_refund_money BEFORE INSERT OR UPDATE OF id,order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate,shop_net_minor,shop_tax_minor
 ON commerce.order_refund_allocations FOR EACH ROW EXECUTE FUNCTION commerce.post_refund_money();
