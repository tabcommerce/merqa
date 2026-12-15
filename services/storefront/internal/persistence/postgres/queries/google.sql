-- name: GoogleTagContainer :one
SELECT COALESCE((SELECT container_id FROM google_tag_containers),'')::text;

-- name: MetaConversionsEnabled :one
SELECT EXISTS(SELECT 1 FROM meta_conversion_settings WHERE enabled);

-- name: EmailMarketingEnabled :one
SELECT EXISTS (SELECT 1 FROM public.klaviyo_settings WHERE enabled)::boolean;
