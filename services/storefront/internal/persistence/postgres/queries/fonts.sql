-- name: LibraryFontFaces :many
-- The files of the families a page uses: platform fonts and the store's own,
-- retired ones included (saved settings keep rendering).
SELECT f.handle, f.name, f.fallback, x.style, x.weight, x.subset, x.unicode_range, x.sha256, x.format
FROM font_families f JOIN font_faces x ON x.family_id = f.id
WHERE f.handle = ANY(sqlc.arg(handles)::text[])
ORDER BY f.handle, x.style, x.weight, x.subset;
