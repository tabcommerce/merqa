-- name: CommercePreviewAdmitted :one
SELECT EXISTS(SELECT 1 FROM preview_sessions p JOIN stores s ON s.singleton
 WHERE p.id=sqlc.arg(session_id) AND p.expires_at>now()
 AND NOT s.billing_paused AND NOT EXISTS(SELECT 1 FROM store_exit e WHERE e.phase<>'connected'));
