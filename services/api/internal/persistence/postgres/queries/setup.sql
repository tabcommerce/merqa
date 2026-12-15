-- name: ReadSetup :one
SELECT s.name,s.samples_installed,
 (s.samples_installed AND EXISTS(SELECT FROM commerce.products p
   WHERE p.created_at > (t.checkout_settings #>> '{onboarding,completed_at}')::timestamptz
      OR p.created_at > (SELECT min(first.created_at) FROM commerce.products first)))::boolean AS own_products,
 (m.singleton IS NOT NULL)::boolean AS has_markets,
 ARRAY(SELECT jsonb_array_elements_text(coalesce(jsonb_path_query_first(m.markets,'$[*] ? (@.primary == true)')->'languages','["en_US"]'::jsonb)))::text[] AS languages,
 coalesce(t.checkout_settings #> '{onboarding,prefilled}','{}'::jsonb)::jsonb AS prefilled,
 coalesce(t.checkout_settings #>> '{onboarding,completed_at}','')::text AS completed_at, coalesce(d.host,'')::text AS primary_domain,
 coalesce(t.checkout_settings #>> '{general,theme_version}', '')::text AS theme_version,
 coalesce(t.checkout_settings #>> '{general,contact_email}', '')::text AS contact_email,
 coalesce(t.checkout_settings #>> '{general,timezone}', 'UTC')::text AS timezone,
 coalesce(t.currency,'USD')::text AS currency, coalesce(t.base_country,'')::text AS country,
 coalesce(nullif(jsonb_path_query_first(m.markets,'$[*] ? (@.primary == true)') #>> '{languages,0}',''),
          'en_US')::text AS locale
FROM stores s LEFT JOIN domains d ON d.is_primary
LEFT JOIN commerce.store_settings t ON t.singleton LEFT JOIN store_markets m ON m.singleton
WHERE s.singleton;

-- name: FirstUserCanReadSetup :one
SELECT EXISTS (SELECT FROM users u WHERE u.id=$1) AND (SELECT count(*) FROM users)=1
AND NOT EXISTS (SELECT FROM memberships) AS allowed;

-- name: LockSetup :exec
SELECT singleton FROM stores WHERE singleton FOR UPDATE;

-- name: ClearSetupPrimary :exec
UPDATE domains SET is_primary=false WHERE is_primary;

-- name: ReplaceSetupPlatform :exec
UPDATE domains d SET host= @host::text,is_primary=true WHERE d.kind='platform'
AND NOT EXISTS (SELECT FROM domains existing WHERE existing.host= @host::text);

-- name: DeleteSetupPlaceholder :exec
DELETE FROM domains WHERE host='starter.invalid';

-- name: SetSetupDomain :exec
INSERT INTO domains(host,kind,is_primary) SELECT @host::text,'platform',true WHERE NOT EXISTS (SELECT FROM domains d WHERE d.host= @host::text);

-- name: SelectSetupDomain :exec
UPDATE domains SET is_primary=true WHERE host=$1 AND NOT is_primary;

-- name: WriteSetupGeneral :exec
-- A new currency brings its own number of decimal places; price_decimals names the places of @currency.
INSERT INTO commerce.store_settings AS s(currency,price_decimals,base_country,checkout_settings)
VALUES (nullif(@currency::text,''),CASE WHEN @currency::text<>'' THEN @price_decimals::smallint END,nullif(@country::text,''),jsonb_build_object('general',@extras::jsonb))
ON CONFLICT(singleton) DO UPDATE SET currency=coalesce(excluded.currency,s.currency),
price_decimals=coalesce(excluded.price_decimals,s.price_decimals),
base_country=coalesce(excluded.base_country,s.base_country),
checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'),'{general}',coalesce(s.checkout_settings->'general','{}') || @extras::jsonb),
version=s.version+1,updated_at=now();

-- name: SaveSetupMetadata :exec
INSERT INTO commerce.store_settings AS s(checkout_settings)
VALUES(jsonb_build_object('onboarding',@metadata::jsonb))
ON CONFLICT(singleton) DO UPDATE SET checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'),'{onboarding}',@metadata::jsonb),
version=s.version+1,updated_at=now();

-- name: SeedSetupBrandName :exec
UPDATE commerce.store_settings
SET checkout_settings = jsonb_set(coalesce(checkout_settings, '{}'), '{brand}',
    coalesce(checkout_settings->'brand', '{}') || jsonb_build_object('name', (SELECT name FROM stores WHERE singleton))),
    version = version + 1, updated_at = now()
WHERE singleton AND coalesce(checkout_settings #>> '{brand,name}', '') = '';

-- name: SeedInclusiveDisplay :exec
INSERT INTO commerce.store_settings AS s(checkout_settings)
VALUES ('{"taxes":{"display_cart":"incl","display_shop":"incl"}}')
ON CONFLICT(singleton) DO UPDATE SET checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'),'{taxes}',
 excluded.checkout_settings->'taxes' || coalesce(s.checkout_settings->'taxes','{}'));
