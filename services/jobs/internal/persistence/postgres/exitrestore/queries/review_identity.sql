-- name: LockReviewRestoreIdentity :one
SELECT store_id FROM public.store_identity WHERE store_id=$1 FOR KEY SHARE;
