-- Collection seeks use the first unread key (inclusive). NULL starts at the
-- smallest value of each non-null key column. The index bound applies to
-- every page, including PostgreSQL generic prepared plans.
-- name: ExportStoreIdentity :one
SELECT (SELECT store_id FROM public.store_identity) AS id, s.name FROM stores s WHERE s.singleton;

-- name: ExportStores :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.created_at, t.password_enabled, t.password_message, t.edge_paused, t.billing_paused, t.suspended_at
    FROM stores t
    WHERE t.singleton
) r;

-- name: ExportStoreExit :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.phase, t.requested_at, t.completed_at
    FROM store_exit t

) r;

-- name: ExportRegionalAssignments :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.desired_node_id, t.active_node_id, t.updated_at, d.name AS desired_name, a.name AS active_name
    FROM regional_assignments t
    LEFT JOIN regional_nodes d ON d.id=t.desired_node_id
    LEFT JOIN regional_nodes a ON a.id=t.active_node_id

) r;

-- name: ExportDomains :many
SELECT jsonb_build_array(r.kind, r.host) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.host, t.kind, t.is_primary, t.serves_market, t.created_at
    FROM domains t
    WHERE (t.kind, t.host) >= (coalesce((@after_key::jsonb->>0)::text, ''),
          coalesce((@after_key::jsonb->>1)::text, ''))
    ORDER BY t.kind, t.host
    LIMIT @page_size::integer
) r ORDER BY r.kind, r.host;

-- name: ExportCustomDomains :many
SELECT jsonb_build_array(r.host) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.host, t.phase, t.provider_status, t.ssl_status, t.created_at
    FROM custom_domains t
    WHERE (t.host) >= (coalesce((@after_key::jsonb->>0)::text, ''))
    ORDER BY t.host
    LIMIT @page_size::integer
) r ORDER BY r.host;

-- name: ExportInplaceOrigins :many
SELECT jsonb_build_array(r.host) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.host, t.source_url, t.origin_ip, t.media_base, t.renewal, t.original_dns, t.state, t.updated_at
    FROM inplace_origins t
    WHERE (t.host) >= (coalesce((@after_key::jsonb->>0)::text, ''))
    ORDER BY t.host
    LIMIT @page_size::integer
) r ORDER BY r.host;

-- name: ExportStoreMarkets :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.version, t.markets, t.fx, t.updated_at
    FROM store_markets t

) r;

-- name: ExportShippingOptions :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.market_id, t.position, t.enabled, t.title, t.free_over, t.rates, t.delivery, t.carriers, (SELECT market->>'name' FROM jsonb_array_elements(m.markets) market
         WHERE market->>'id'=t.market_id LIMIT 1) AS market_name
    FROM shipping_options t
    LEFT JOIN store_markets m ON true
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::bigint, '-9223372036854775808'::bigint))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportGoogleTagContainers :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.container_id
    FROM google_tag_containers t

) r;

-- name: ExportGoogleOfferRules :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.destination, t.choice, t.merchant_selected, t.imported_rule, t.imported_plugin, t.fallback_prefix, t.base, t.prefix, t.suffix, t.meta_key, t.inherit, t.plugin, t.evidence, t.revision, t.applied_at
    FROM feed_id_rules t

) r;

-- name: ExportMetaConversionSettings :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.pixel_id, t.revision, t.enabled, t.state, t.funnel_events, (octet_length(t.sealed_token)>0) AS configured
    FROM meta_conversion_settings t

) r;

-- name: ExportNotificationSettings :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.revision, t.verified_revision, (octet_length(t.sealed_config)>0) AS configured
    FROM notification_settings t

) r;

-- name: ExportEmailFeedbackSettings :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT (octet_length(t.sealed_secret)>0) AS configured, t.last_event_at
    FROM email_feedback_settings t
) r;

-- name: ExportEmailSuppressions :many
SELECT jsonb_build_array(r.address) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.address, t.reason, t.detail, t.created_at, t.updated_at
    FROM email_suppressions t
    WHERE t.address >= coalesce(@after_key::jsonb->>0, '')
    ORDER BY t.address
    LIMIT @page_size::integer
) r ORDER BY r.address;

-- name: ExportNotificationTemplates :many
SELECT jsonb_build_array(r.key) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.key, t.enabled, t.subject, t.html, t.revision
    FROM notification_templates t
    WHERE (t.key) >= (coalesce((@after_key::jsonb->>0)::text, ''))
    ORDER BY t.key
    LIMIT @page_size::integer
) r ORDER BY r.key;

-- name: ExportNotificationTemplateTexts :many
SELECT jsonb_build_array(r.key,r.language) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.key, t.language, t.subject, t.html, t.updated_at
    FROM notification_template_texts t
    WHERE (t.key,t.language) >= (coalesce(@after_key::jsonb->>0,''),coalesce(@after_key::jsonb->>1,''))
    ORDER BY t.key,t.language
    LIMIT @page_size::integer
) r ORDER BY r.key,r.language;

-- name: ExportNotificationDeliveries :many
SELECT jsonb_build_array(r.event_id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.event_id, t.template, t.state, t.provider, t.test, t.created_at, t.updated_at, t.last_failed_at, t.accepted_at, nullif(t.order_id, 0) AS order_id
    FROM notification_deliveries t
    WHERE (t.event_id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.event_id
    LIMIT @page_size::integer
) r ORDER BY r.event_id;

-- name: ExportReviewSettings :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.enabled, t.delay_days, t.reminder_days, t.enabled_at, t.version
    FROM review_settings t

) r;

-- name: ExportStorePaymentConnections :many
SELECT jsonb_build_array(r.provider, r.live) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.provider, t.live, t.status, t.provider_account_id, t.charges_enabled, t.bound_at, t.updated_at
    FROM store_payment_connections t
    WHERE (t.provider, t.live) >= (coalesce((@after_key::jsonb->>0)::text, ''),
          coalesce((@after_key::jsonb->>1)::boolean, false))
    ORDER BY t.provider, t.live
    LIMIT @page_size::integer
) r ORDER BY r.provider, r.live;

-- name: ExportPaymentCaptures :many
SELECT jsonb_build_array(t.id) AS next_key, to_jsonb(t) AS item
FROM commerce.payment_capture_history t
WHERE t.id >= coalesce((@after_key::jsonb->>0)::uuid,'00000000-0000-0000-0000-000000000000'::uuid)
ORDER BY t.id LIMIT @page_size::integer;

-- name: ExportPaymentRefunds :many
SELECT jsonb_build_array(t.id) AS next_key, to_jsonb(t) AS item
FROM commerce.payment_refund_history t
WHERE t.id >= coalesce(@after_key::jsonb->>0,'')
ORDER BY t.id LIMIT @page_size::integer;

-- name: ExportReadyMedia :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.content_type, t.body_bytes, encode(t.source_sha256,'hex') AS source_sha256, t.public_key
    FROM merchant_media_uploads t
    WHERE t.state='ready'
      AND t.id >= coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
    ORDER BY t.id LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportMediaUsage :many
SELECT to_jsonb(r) AS item
FROM (SELECT t.allocated_bytes FROM merchant_media_usage t) r;

-- name: ExportMerchantMediaRetention :many
SELECT to_jsonb(r) AS item
FROM (
    SELECT t.state, t.entitled, t.observed_at, t.purge_after
    FROM merchant_media_retention t

) r;

-- name: ExportApplicationInstallations :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.name, t.topics, t.creator_id, t.token_id, k.name AS integration_key_name, t.desired_state, t.revision, t.created_at, t.updated_at, (octet_length(t.config)>0) IS TRUE AS configured
    FROM application_installations t
    LEFT JOIN integration_tokens k ON k.id=t.token_id
    WHERE t.topics<>ARRAY['app.uninstalled'] AND (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportIntegrationTokens :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.kind, t.name, t.scopes, t.created_at, t.expires_at, t.revoked_at, t.last_used_at, t.deleted_at
    FROM integration_tokens t
    WHERE t.kind='owner' AND (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportMemberships :many
SELECT jsonb_build_array(r.user_id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.user_id, t.role, t.created_at, t.suspended_at, u.name, u.email
    FROM memberships t
    JOIN users u ON u.id=t.user_id
    WHERE (t.user_id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.user_id
    LIMIT @page_size::integer
) r ORDER BY r.user_id;

-- name: ExportTeamMembers :many
SELECT jsonb_build_array(r.user_id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.user_id, t.role, t.role_id, t.grants, t.revision, t.created_at, t.updated_at, t.suspended_at, u.name, u.email, r.name AS role_name
    FROM team_members t
    JOIN users u ON u.id=t.user_id
    LEFT JOIN team_roles r ON r.id=t.role_id
    WHERE (t.user_id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.user_id
    LIMIT @page_size::integer
) r ORDER BY r.user_id;

-- name: ExportTeamRoles :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.name, t.description, t.permissions, t.revision, t.created_at, t.updated_at
    FROM team_roles t
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportTeamInvitations :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.email, t.role, t.role_id, t.grants, t.created_at, t.expires_at, t.accepted_at, t.revoked_at, r.name AS role_name
    FROM team_invitations t
    LEFT JOIN team_roles r ON r.id=t.role_id
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportSessionDrops :many
SELECT jsonb_build_array(r.day) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.day, t.sessions
    FROM session_drops t
    WHERE (t.day) >= (coalesce((@after_key::jsonb->>0)::date, '-infinity'::date))
    ORDER BY t.day
    LIMIT @page_size::integer
) r ORDER BY r.day;

-- name: ExportAuditEvents :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.user_id, t.action, t.resource_type, t.outcome, t.created_at
    FROM audit_events t
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::bigint, '-9223372036854775808'::bigint))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportFontFamilies :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.handle, t.name, t.category, t.fallback, t.license, t.source, t.status, t.created_at, t.updated_at
    FROM font_families t
    WHERE t.scope='store' AND (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportFontFaces :many
SELECT jsonb_build_array(r.family_id, r.style, r.weight, r.subset) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.family_id, t.style, t.weight, t.subset, t.unicode_range, t.size, t.format, f.handle AS family_handle, encode(t.sha256,'hex') AS sha256
    FROM font_faces t
    JOIN font_families f ON f.id=t.family_id AND f.scope='store'
    WHERE (t.family_id, t.style, t.weight, t.subset) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid),
          coalesce((@after_key::jsonb->>1)::text, ''),
          coalesce((@after_key::jsonb->>2)::integer, '-2147483648'::integer),
          coalesce((@after_key::jsonb->>3)::text, ''))
    ORDER BY t.family_id, t.style, t.weight, t.subset
    LIMIT @page_size::integer
) r ORDER BY r.family_id, r.style, r.weight, r.subset;

-- name: ExportThemes :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.name, t.role, t.version, t.created_at, t.updated_at, t.starter_version, t.catalog_entry_id, t.catalog_release_id, encode(t.starter_release,'hex') AS starter_digest
    FROM themes t
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportThemeOrigins :many
SELECT jsonb_build_array(r.theme_id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.theme_id, t.source_theme_id, t.source_revision_id, h.name AS theme_name, o.name AS source_theme_name
    FROM theme_origins t
    LEFT JOIN themes h ON h.id=t.theme_id
    LEFT JOIN themes o ON o.id=t.source_theme_id
    WHERE (t.theme_id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.theme_id
    LIMIT @page_size::integer
) r ORDER BY r.theme_id;

-- name: ExportThemeRevisions :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.theme_id, t.theme_version, t.predecessor_id, t.source, t.protocol_version, t.created_at, t.starter_version, t.catalog_entry_id, t.catalog_release_id, h.name AS theme_name, encode(t.digest,'hex') AS digest, encode(t.starter_release,'hex') AS starter_digest
    FROM theme_revisions t
    LEFT JOIN themes h ON h.id=t.theme_id
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportThemeRevisionFiles :many
SELECT jsonb_build_array(r.revision_id, r.path) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.revision_id, t.path, t.size, encode(t.sha256,'hex') AS sha256
    FROM theme_revision_files t
    WHERE (t.revision_id, t.path) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid),
          coalesce((@after_key::jsonb->>1)::text, ''))
    ORDER BY t.revision_id, t.path
    LIMIT @page_size::integer
) r ORDER BY r.revision_id, r.path;

-- name: ExportThemePublicationPins :many
SELECT jsonb_build_array(r.slot) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.slot, t.revision_id
    FROM theme_publication_pins t
    WHERE (t.slot) >= (coalesce((@after_key::jsonb->>0)::text, ''))
    ORDER BY t.slot
    LIMIT @page_size::integer
) r ORDER BY r.slot;

-- name: ExportThemePublications :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.theme_id, t.revision_id, t.previous_revision_id, t.theme_version, t.created_at, h.name AS theme_name
    FROM theme_publications t
    LEFT JOIN themes h ON h.id=t.theme_id
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportThemeSchedules :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.id, t.theme_id, t.revision_id, t.theme_version, t.requires_custom_data,
           t.request->'expected_main_theme_id' AS expected_main_theme_id,
           t.request->'expected_main_revision_id' AS expected_main_revision_id,
           t.request->'expected_source_revision_id' AS expected_source_revision_id,
           t.request->'acknowledge_source_drift' AS acknowledge_source_drift, t.run_at, t.state, t.created_at, t.updated_at, h.name AS theme_name
    FROM theme_schedules t
    LEFT JOIN themes h ON h.id=t.theme_id
    WHERE (t.id) >= (coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid))
    ORDER BY t.id
    LIMIT @page_size::integer
) r ORDER BY r.id;

-- name: ExportContentRefs :many
-- Each digest must be reachable from this store. Platform catalog fonts are shared
-- assets and are intentionally outside the merchant upload collection.
SELECT r.sha256, (CASE WHEN min(r.min_size)=max(r.max_size) THEN max(r.max_size) ELSE -1 END)::integer AS size
FROM (
    (SELECT v.sha256, min(v.size) AS min_size, max(v.size) AS max_size FROM theme_revision_files v
     WHERE v.sha256 > @after_hash::bytea
     GROUP BY v.sha256 ORDER BY v.sha256 LIMIT 128)
    UNION ALL
    (SELECT face.sha256, min(face.size) AS min_size, max(face.size) AS max_size FROM font_faces face
     JOIN font_families family ON family.id=face.family_id AND family.scope='store'
     WHERE face.sha256 > @after_hash::bytea
     GROUP BY face.sha256 ORDER BY face.sha256 LIMIT 128)
) r
GROUP BY r.sha256 ORDER BY r.sha256 LIMIT 128;

-- name: ExportConsentCounts :many
SELECT jsonb_build_array(r.day, r.market) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.day, t.market, t.shown, t.accepted, t.rejected
    FROM consent_daily t
    WHERE (t.day, t.market) >= (coalesce((@after_key::jsonb->>0)::date, '-infinity'::date), coalesce(@after_key::jsonb->>1, ''))
    ORDER BY t.day, t.market
    LIMIT @page_size::integer
) r ORDER BY r.day, r.market;

-- name: ExportVerificationTags :many
SELECT jsonb_build_array(r.name, r.content) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT t.name, t.content FROM site_verification_tags t
    WHERE (t.name, t.content) >= (coalesce(@after_key::jsonb->>0,''), coalesce(@after_key::jsonb->>1,''))
    ORDER BY t.name, t.content LIMIT @page_size::integer
) r ORDER BY r.name, r.content;

-- name: ArchivePaymentIdentity :one
SELECT store_id FROM public.store_identity;

-- name: ExportExternalApps :many
SELECT jsonb_build_array(r.id) AS next_key, to_jsonb(r) AS item
FROM (
    SELECT id, client_id, name, metadata, manifest_digest, metafield_namespace, scopes,
           state, credential_state, installer_id, verified, installed_at, uninstalled_at, purge_at, revision
    FROM external_apps
    WHERE (purge_at IS NULL OR purge_at > now())
      AND id >= coalesce((@after_key::jsonb->>0)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
    ORDER BY id
    LIMIT @page_size::integer
) r ORDER BY r.id;
