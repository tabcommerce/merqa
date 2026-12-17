-- previous-release: 000040_database_theme_catalog
-- Physical replenishment has no dependency on marketing subscriptions.
CREATE TABLE commerce.purchase_settings (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 enrolling boolean NOT NULL DEFAULT false,
 notices boolean NOT NULL DEFAULT false,
 charging boolean NOT NULL DEFAULT false,
 extensions boolean NOT NULL DEFAULT false,
 quarantined boolean NOT NULL DEFAULT false,
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK (NOT quarantined OR NOT (charging OR enrolling OR notices))
);
INSERT INTO commerce.purchase_settings DEFAULT VALUES;

CREATE TABLE commerce.purchase_plans (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 product_id bigint NOT NULL CHECK (product_id>0),
 variant_id bigint CHECK (variant_id>0),
 market_id text NOT NULL CHECK (market_id<>''),
 currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
 current_version bigint NOT NULL DEFAULT 1 CHECK (current_version>0),
 enrolling boolean NOT NULL DEFAULT false,
 frozen boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX purchase_plans_product ON commerce.purchase_plans(product_id,variant_id,market_id);

CREATE TABLE commerce.purchase_plan_versions (
 plan_id uuid NOT NULL REFERENCES commerce.purchase_plans(id),
 version bigint NOT NULL CHECK (version>0),
 weeks integer NOT NULL CHECK (weeks IN (4,6,8)),
 discount_bps integer NOT NULL CHECK (discount_bps BETWEEN 0 AND 9999),
 shipping_method text NOT NULL CHECK (shipping_method<>''),
 terms text NOT NULL CHECK (btrim(terms)<>''),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (plan_id,version)
);

-- Retain immutable subject and product IDs even after a catalog or customer
-- deletion. No cascades can remove consent evidence or a paid cycle.
CREATE TABLE commerce.purchase_contracts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 customer_id bigint NOT NULL CHECK (customer_id>0),
 plan_id uuid NOT NULL,
 plan_version bigint NOT NULL,
 quantity bigint NOT NULL CHECK (quantity BETWEEN 1 AND 1000000),
 address jsonb NOT NULL CHECK (jsonb_typeof(address)='object'),
 timezone text NOT NULL CHECK (timezone<>''),
 anchor_date date NOT NULL,
 local_time time NOT NULL,
 weeks integer NOT NULL CHECK (weeks IN (4,6,8)),
 next_due_at timestamptz,
 status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','paused','cancelled')),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 block_reason text NOT NULL DEFAULT '',
 authorization_version bigint NOT NULL DEFAULT 1 CHECK (authorization_version>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(plan_id,plan_version) REFERENCES commerce.purchase_plan_versions(plan_id,version)
);
CREATE INDEX purchase_contracts_customer ON commerce.purchase_contracts(customer_id,id);
CREATE INDEX purchase_contracts_due ON commerce.purchase_contracts(next_due_at,id) WHERE status='active';

CREATE TABLE commerce.recurring_authorizations (
 contract_id uuid NOT NULL REFERENCES commerce.purchase_contracts(id),
 version bigint NOT NULL CHECK (version>0),
 terms text NOT NULL CHECK (btrim(terms)<>''),
 locale text NOT NULL CHECK (locale<>''),
 unit_cap bigint NOT NULL CHECK (unit_cap>0),
 shipping_cap bigint NOT NULL CHECK (shipping_cap>=0),
 total_cap bigint NOT NULL CHECK (total_cap>0),
 accepted_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz,
 PRIMARY KEY (contract_id,version)
);

CREATE TABLE commerce.purchase_cycles (
 contract_id uuid NOT NULL REFERENCES commerce.purchase_contracts(id),
 cycle integer NOT NULL CHECK (cycle>0),
 due_at timestamptz NOT NULL,
 contract_version bigint NOT NULL CHECK (contract_version>0),
 authorization_version bigint NOT NULL,
 status text NOT NULL CHECK(status IN ('scheduled','notified','blocked','skipped','pending','admitted','processing','paid','failed')),
 notice_quote jsonb,
 notice_at timestamptz,
 notice_receipt text,
 notice_deadline timestamptz,
 quote jsonb,
 intent jsonb,
 order_id bigint UNIQUE CHECK (order_id>0),
 checkout_id text UNIQUE CHECK (checkout_id<>''),
 block_reason text NOT NULL DEFAULT '',
 lease_id uuid,
 lease_until timestamptz,
 admitted_at timestamptz,
 next_check_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (contract_id,cycle),
 FOREIGN KEY (contract_id,authorization_version) REFERENCES commerce.recurring_authorizations(contract_id,version),
 CHECK ((lease_id IS NULL)=(lease_until IS NULL))
);
CREATE UNIQUE INDEX purchase_cycles_unsettled ON commerce.purchase_cycles(contract_id)
 WHERE status IN ('pending','admitted','processing');
CREATE INDEX purchase_cycles_due ON commerce.purchase_cycles(due_at,contract_id) WHERE status IN ('scheduled','notified');
CREATE INDEX purchase_cycles_check ON commerce.purchase_cycles(next_check_at,contract_id) WHERE next_check_at IS NOT NULL;

CREATE TABLE commerce.purchase_events (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 contract_id uuid NOT NULL REFERENCES commerce.purchase_contracts(id),
 version bigint NOT NULL CHECK(version>0),
 cycle integer CHECK (cycle>0),
 kind text NOT NULL CHECK (kind<>''),
 actor text NOT NULL CHECK (actor<>''),
 reason text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 published_at timestamptz,
 mail_done_at timestamptz,
 mail_lease_until timestamptz
);
CREATE INDEX purchase_events_pending ON commerce.purchase_events(created_at,id) WHERE published_at IS NULL;
CREATE INDEX purchase_events_mail ON commerce.purchase_events(created_at,id) WHERE mail_done_at IS NULL;
CREATE INDEX purchase_events_contract ON commerce.purchase_events(contract_id,version);

CREATE TABLE commerce.recurring_bindings (
 contract_id uuid NOT NULL,
 authorization_version bigint NOT NULL,
 source text NOT NULL CHECK (source<>''),
 merchant text NOT NULL CHECK (merchant<>''),
 mode text NOT NULL CHECK (mode IN ('test','live')),
 connection_generation bigint NOT NULL CHECK (connection_generation>0),
 customer_ref text NOT NULL CHECK(customer_ref<>''),
 method_ref text,
 setup_ref text,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (contract_id,authorization_version),
 FOREIGN KEY (contract_id,authorization_version) REFERENCES commerce.recurring_authorizations(contract_id,version)
);

CREATE TABLE commerce.purchase_attempts (
 contract_id uuid NOT NULL,
 cycle integer NOT NULL,
 attempt bigint NOT NULL CHECK (attempt>0),
 provider_ref text UNIQUE,
 status text NOT NULL CHECK (status IN ('created','admitted','processing','requires_action','declined','captured','cancelled','unknown')),
 admitted_at timestamptz,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (contract_id,cycle,attempt),
 FOREIGN KEY (contract_id,cycle) REFERENCES commerce.purchase_cycles(contract_id,cycle)
);
CREATE UNIQUE INDEX purchase_attempts_one_open_or_paid ON commerce.purchase_attempts(contract_id,cycle)
 WHERE status NOT IN ('declined','cancelled');

CREATE FUNCTION commerce.guard_purchase_history() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 CASE TG_TABLE_NAME
 WHEN 'purchase_contracts' THEN
   IF (OLD.status='cancelled' AND NEW.status<>'cancelled') OR NEW.version<OLD.version OR NEW.authorization_version<OLD.authorization_version THEN
     RAISE EXCEPTION 'purchase contract cannot be rewound' USING ERRCODE='23514';
   END IF;
 WHEN 'purchase_cycles' THEN
   IF (OLD.checkout_id IS NOT NULL AND NEW.checkout_id IS DISTINCT FROM OLD.checkout_id)
      OR (OLD.order_id IS NOT NULL AND NEW.order_id IS DISTINCT FROM OLD.order_id)
      OR (OLD.admitted_at IS NOT NULL AND NEW.admitted_at IS DISTINCT FROM OLD.admitted_at)
      OR (OLD.status IN ('paid','skipped') AND NEW.status<>OLD.status) THEN
     RAISE EXCEPTION 'purchase cycle cannot be reassigned or reopened' USING ERRCODE='23514';
   END IF;
 WHEN 'purchase_attempts' THEN
   IF (OLD.provider_ref IS NOT NULL AND NEW.provider_ref IS DISTINCT FROM OLD.provider_ref)
      OR (OLD.admitted_at IS NOT NULL AND NEW.admitted_at IS DISTINCT FROM OLD.admitted_at)
      OR (OLD.status IN ('captured','declined','cancelled') AND NEW.status<>OLD.status) THEN
     RAISE EXCEPTION 'purchase attempt cannot be reassigned or reopened' USING ERRCODE='23514';
   END IF;
 WHEN 'recurring_authorizations' THEN
   IF OLD.revoked_at IS NOT NULL AND NEW.revoked_at IS DISTINCT FROM OLD.revoked_at THEN
     RAISE EXCEPTION 'recurring consent already revoked' USING ERRCODE='23514';
   END IF;
 END CASE;
 RETURN NEW;
END
$$;
CREATE TRIGGER guard_purchase_history BEFORE UPDATE ON commerce.purchase_contracts FOR EACH ROW EXECUTE FUNCTION commerce.guard_purchase_history();
CREATE TRIGGER guard_purchase_history BEFORE UPDATE ON commerce.purchase_cycles FOR EACH ROW EXECUTE FUNCTION commerce.guard_purchase_history();
CREATE TRIGGER guard_purchase_history BEFORE UPDATE ON commerce.purchase_attempts FOR EACH ROW EXECUTE FUNCTION commerce.guard_purchase_history();
CREATE TRIGGER guard_purchase_history BEFORE UPDATE ON commerce.recurring_authorizations FOR EACH ROW EXECUTE FUNCTION commerce.guard_purchase_history();
-- The storefront can carry forward the same customer's saved method only
-- across adjacent authorizations of one contract. Never return a provider
-- identifier or allow a method to be supplied by the storefront.
CREATE FUNCTION commerce.reauthorize_purchase(uuid,bigint) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 PERFORM 1 FROM commerce.purchase_contracts c
 WHERE c.id=$1 AND c.authorization_version=$2 AND $2>1 AND c.status IN ('active','paused')
 FOR UPDATE;
 IF NOT FOUND THEN RETURN false; END IF;
 INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref,setup_ref)
 SELECT b.contract_id,$2,b.source,b.merchant,b.mode,b.connection_generation,b.customer_ref,b.method_ref,b.setup_ref
 FROM commerce.recurring_bindings b JOIN commerce.recurring_authorizations prior
   ON (prior.contract_id,prior.version)=(b.contract_id,b.authorization_version)
 JOIN commerce.recurring_authorizations renewed ON renewed.contract_id=b.contract_id AND renewed.version=$2
 WHERE b.contract_id=$1 AND b.authorization_version=$2-1 AND b.method_ref IS NOT NULL
   AND prior.revoked_at IS NOT NULL AND renewed.revoked_at IS NULL
   AND NOT EXISTS (SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=$1 AND y.status IN ('pending','admitted','processing'))
   AND NOT EXISTS (SELECT FROM commerce.purchase_settings WHERE quarantined)
 ON CONFLICT DO NOTHING;
 RETURN FOUND;
END
$$;
REVOKE ALL ON FUNCTION commerce.reauthorize_purchase(uuid,bigint) FROM PUBLIC;

-- Serialize enrollment with an erasure request for this store and native
-- customer. An email alone never identifies an account.
CREATE FUNCTION commerce.purchase_privacy() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 IF TG_TABLE_NAME='privacy_erasures' THEN
   IF NEW.customer_id IS NULL OR NOT EXISTS (SELECT FROM public.store_identity WHERE store_id=NEW.customer_source_id) THEN
     RETURN NEW;
   END IF;
   PERFORM pg_advisory_xact_lock(hashtextextended('purchase-privacy:'||NEW.customer_id::text,0));
   WITH stopped AS (
     UPDATE commerce.purchase_contracts c SET status='cancelled',address='{}',next_due_at=NULL,
       block_reason='erased',version=version+1,updated_at=now()
     WHERE c.customer_id=NEW.customer_id AND (c.status<>'cancelled' OR c.address<>'{}')
     RETURNING c.id,c.version
   ), revoked AS (
     UPDATE commerce.recurring_authorizations a SET revoked_at=now()
     FROM stopped s WHERE a.contract_id=s.id AND a.revoked_at IS NULL
   ), invalidated AS (
     UPDATE commerce.purchase_cycles y SET status='skipped',block_reason='erased',intent=NULL,
       next_check_at=NULL,lease_id=NULL,lease_until=NULL,updated_at=now()
     FROM stopped s WHERE y.contract_id=s.id AND y.admitted_at IS NULL
       AND y.status IN ('scheduled','notified','blocked','pending')
   ), suppressed AS (
     UPDATE commerce.purchase_events e SET mail_done_at=now(),mail_lease_until=NULL
     FROM stopped s WHERE e.contract_id=s.id AND e.mail_done_at IS NULL
   )
   INSERT INTO commerce.purchase_events(contract_id,version,kind,actor,mail_done_at)
   SELECT id,version,'cancelled','privacy',now() FROM stopped;
 ELSE
   PERFORM pg_advisory_xact_lock(hashtextextended('purchase-privacy:'||NEW.customer_id::text,0));
   IF EXISTS (SELECT FROM commerce.privacy_erasures e JOIN public.store_identity i ON i.store_id=e.customer_source_id
               WHERE e.customer_id=NEW.customer_id AND e.state<>'completed') THEN
     RAISE EXCEPTION 'purchase enrollment is unavailable' USING ERRCODE='23514';
   END IF;
 END IF;
 RETURN NEW;
END
$$;
REVOKE ALL ON FUNCTION commerce.purchase_privacy() FROM PUBLIC;
CREATE TRIGGER purchase_privacy AFTER INSERT ON commerce.privacy_erasures FOR EACH ROW EXECUTE FUNCTION commerce.purchase_privacy();
CREATE TRIGGER purchase_privacy BEFORE INSERT ON commerce.purchase_contracts FOR EACH ROW EXECUTE FUNCTION commerce.purchase_privacy();

ALTER TABLE public.app_event_deliveries DROP CONSTRAINT app_event_deliveries_topic_check,
    ADD CONSTRAINT app_event_deliveries_topic_check CHECK ((topic = ANY (ARRAY['form.submitted'::text, 'app.test'::text, 'app.uninstalled'::text, 'catalog.sync_required'::text, 'product.changed'::text, 'product.deleted'::text, 'inventory.changed'::text, 'collection.changed'::text, 'collection.deleted'::text, 'discount.changed'::text, 'discount.deleted'::text, 'checkout.abandoned'::text, 'order.created'::text, 'order.paid'::text, 'order.fulfilled'::text, 'order.cancelled'::text, 'order.refunded'::text, 'subscription.changed'::text, 'product.viewed'::text, 'cart.added'::text, 'purchase_contract.activated'::text, 'purchase_contract.renewed'::text, 'purchase_contract.attention'::text, 'purchase_contract.skipped'::text, 'purchase_contract.paused'::text, 'purchase_contract.cancelled'::text])));
ALTER TABLE public.integration_tokens DROP CONSTRAINT integration_tokens_scopes_check,
    ADD CONSTRAINT integration_tokens_scopes_check CHECK ((((cardinality(scopes) >= 1) AND (cardinality(scopes) <= 24)) AND (scopes <@ ARRAY['products.read'::text, 'products.write'::text, 'inventory.read'::text, 'inventory.write'::text, 'collections.read'::text, 'collections.write'::text, 'discounts.read'::text, 'discounts.write'::text, 'markets.read'::text, 'orders.read'::text, 'orders.write'::text, 'shipments.write'::text, 'recoveries.read'::text, 'recoveries.write'::text, 'reviews.read'::text, 'reviews.write'::text, 'reviews.settings'::text, 'forms.read'::text, 'subscriptions.read'::text, 'customers.read'::text, 'customers.write'::text, 'purchase_contracts.read'::text])));

-- Commit hints wake split workers to recompute durable deadlines. Provider
-- dispatch still requires independent admission in the payment process.
CREATE TRIGGER store_work AFTER INSERT ON commerce.purchase_events
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT OR UPDATE OF next_check_at ON commerce.purchase_cycles
 FOR EACH ROW WHEN (NEW.next_check_at IS NOT NULL) EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT OR UPDATE OF next_due_at,status,block_reason ON commerce.purchase_contracts
 FOR EACH ROW WHEN (NEW.status='active' AND NEW.next_due_at IS NOT NULL AND NEW.block_reason='')
 EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER UPDATE OF frozen ON commerce.purchase_plans
 FOR EACH ROW WHEN (OLD.frozen IS DISTINCT FROM NEW.frozen) EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER UPDATE OF notices,charging,extensions,quarantined ON commerce.purchase_settings
 FOR EACH ROW WHEN ((OLD.notices,OLD.charging,OLD.extensions,OLD.quarantined) IS DISTINCT FROM
                   (NEW.notices,NEW.charging,NEW.extensions,NEW.quarantined))
 EXECUTE FUNCTION public.hint_store_work();

-- A bounce or complaint can arrive after the notice check but before
-- confirmation. Use the indexed native customer address here, without
-- granting the payment process access to customers or suppression lists.
CREATE FUNCTION commerce.suppress_purchase_notice() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 WITH targets AS MATERIALIZED (
   SELECT c.id FROM commerce.customers k
   JOIN commerce.purchase_contracts c ON c.customer_id=k.id
   WHERE lower(btrim(k.email))=NEW.address AND c.status='active' AND c.block_reason=''
     AND EXISTS (SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=c.id
       AND y.cycle>1 AND y.admitted_at IS NULL AND y.status IN ('scheduled','notified','pending'))
   ORDER BY c.id FOR UPDATE OF c
 ), blocked AS (
   UPDATE commerce.purchase_cycles y SET status='blocked',block_reason='notice_suppressed',
     intent=NULL,next_check_at=NULL,lease_id=NULL,lease_until=NULL,updated_at=now()
   FROM targets t WHERE y.contract_id=t.id AND y.cycle>1 AND y.admitted_at IS NULL
     AND y.status IN ('scheduled','notified','pending')
   RETURNING y.contract_id,y.cycle
 ), stopped AS (
   UPDATE commerce.purchase_contracts c SET block_reason='notice_suppressed',version=version+1,updated_at=now()
   WHERE c.id IN (SELECT contract_id FROM blocked)
   RETURNING c.id,c.version
 )
 INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason)
 SELECT c.id,c.version,y.cycle,'attention','email_feedback','notice_suppressed'
 FROM stopped c JOIN blocked y ON y.contract_id=c.id;
 RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION commerce.suppress_purchase_notice() FROM PUBLIC;
CREATE TRIGGER suppress_purchase_notice AFTER INSERT OR UPDATE ON public.email_suppressions
 FOR EACH ROW WHEN (NEW.reason IN ('bounced','complained')) EXECUTE FUNCTION commerce.suppress_purchase_notice();
