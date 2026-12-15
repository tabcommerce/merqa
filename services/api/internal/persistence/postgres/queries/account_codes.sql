-- name: LockUser :one
SELECT * FROM users WHERE id=$1 FOR UPDATE;
-- name: LockUserByEmail :one
SELECT * FROM users WHERE email=$1 FOR UPDATE;
-- name: PermitAccountMail :one
-- One email a minute and five per window (a day) per account and purpose.
INSERT INTO account_mail_limits(user_id,purpose,last_requested_at,window_started_at,request_count)
VALUES(sqlc.arg(user_id),sqlc.arg(purpose),sqlc.arg(now_at),sqlc.arg(now_at),1)
ON CONFLICT(user_id,purpose) DO UPDATE SET last_requested_at=EXCLUDED.last_requested_at,
window_started_at=CASE WHEN account_mail_limits.window_started_at<=sqlc.arg(window_start)::timestamptz THEN EXCLUDED.window_started_at ELSE account_mail_limits.window_started_at END,
request_count=CASE WHEN account_mail_limits.window_started_at<=sqlc.arg(window_start)::timestamptz THEN 1 ELSE account_mail_limits.request_count+1 END
WHERE account_mail_limits.last_requested_at<=sqlc.arg(minute_ago)::timestamptz AND (account_mail_limits.request_count<5 OR account_mail_limits.window_started_at<=sqlc.arg(window_start)::timestamptz)
RETURNING user_id;
-- name: PutAccountCode :exec
-- A new code replaces the previous one for the same purpose. The row is also
-- the failure budget: attempts counts wrong codes since created_at, across
-- reissued codes, and starts over only once that window has passed.
INSERT INTO account_codes(user_id,purpose,code_hash,attempts,created_at,expires_at)
VALUES(sqlc.arg(user_id),sqlc.arg(purpose),sqlc.arg(code_hash),0,sqlc.arg(created_at),sqlc.arg(expires_at))
ON CONFLICT(user_id,purpose) DO UPDATE SET code_hash=EXCLUDED.code_hash,expires_at=EXCLUDED.expires_at,
attempts=CASE WHEN account_codes.attempts=0 OR account_codes.created_at<=sqlc.arg(window_start)::timestamptz THEN 0 ELSE account_codes.attempts END,
created_at=CASE WHEN account_codes.attempts=0 OR account_codes.created_at<=sqlc.arg(window_start)::timestamptz THEN EXCLUDED.created_at ELSE account_codes.created_at END;
-- name: GetAccountCodeBudget :one
-- The code row whether or not the code expired, for its failure budget.
SELECT attempts, created_at FROM account_codes WHERE user_id=$1 AND purpose=$2;
-- name: GetAccountCode :one
SELECT * FROM account_codes WHERE user_id=$1 AND purpose=$2 AND expires_at>$3;
-- name: RecordAccountCodeFailure :exec
UPDATE account_codes SET attempts=attempts+1 WHERE user_id=$1 AND purpose=$2;
-- name: DeleteAccountCode :exec
DELETE FROM account_codes WHERE user_id=$1 AND purpose=$2;
-- name: DeleteAccountCodes :exec
DELETE FROM account_codes WHERE user_id=$1;
-- name: VerifyAccountEmail :exec
UPDATE users SET email_verified_at=COALESCE(email_verified_at,$2) WHERE id=$1;
-- name: ResetAccountPassword :exec
UPDATE users SET password_hash=$2,failed_sign_ins=0,locked_until=NULL,email_verified_at=COALESCE(email_verified_at,$3) WHERE id=$1;
-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id=$1;
