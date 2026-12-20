-- name: UpdatePolicyPage :execrows
-- The policy editor owns only the text and publication state. Keep the
-- existing handle, images, template and search listing exactly as stored.
UPDATE commerce.content_entries
SET title = @page_title::text, body_html = @body::text, status = @page_status::text,
    published_at = CASE WHEN @page_status = 'publish' THEN coalesce(published_at,now()) ELSE published_at END,
    version = version + 1, updated_at = now()
WHERE kind = 'page' AND id = @page_id AND version = @expected_version;
