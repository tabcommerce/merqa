-- name: ClaimEnrollment :execrows
INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,enrollment_pending)
VALUES ($1,$2,$3,$4,$5,true)
ON CONFLICT(provider,mode,generation) DO NOTHING;

-- name: StoreOriginalGrant :execrows
UPDATE commerce.payment_grants SET sealed=$6,enrollment_pending=false
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5
  AND enrollment_pending;

-- name: EnrollmentGenerationUsed :one
SELECT EXISTS(SELECT FROM commerce.payment_grants WHERE provider=$1 AND mode=$2 AND generation=$3);

-- name: LoadOriginalGrant :one
SELECT sealed,now()::timestamptz AS read_at FROM commerce.payment_grants
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5
  AND sealed IS NOT NULL;

-- name: RevokeOriginalGrant :execrows
-- Keeps why an already ended generation ended.
UPDATE commerce.payment_grants SET sealed=NULL,enrollment_pending=false,renewal_claimed_until=NULL,ended=COALESCE(ended,'owner_revoked')
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5;

-- name: OriginalGrantEnded :one
SELECT COALESCE(ended,'')::text FROM commerce.payment_grants
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5;

-- name: ClaimGrantRenewal :execrows
-- Commits before the provider request, so one process sends per lease. The
-- lease an unknown outcome leaves behind spaces out the next attempt.
UPDATE commerce.payment_grants SET renewal_claimed_until=now()+interval '30 seconds'
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5
  AND sealed=sqlc.arg(read)::bytea
  AND (renewal_claimed_until IS NULL OR renewal_claimed_until<=now());

-- name: StoreRenewedGrant :execrows
-- Only over the ciphertext that was read: a revocation in between wins.
UPDATE commerce.payment_grants SET sealed=sqlc.arg(sealed)::bytea,renewal_claimed_until=NULL
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5
  AND sealed=sqlc.arg(read)::bytea;

-- name: EndRefusedGrant :execrows
-- The provider refused the renewal itself. Destroys the credential like a revocation.
UPDATE commerce.payment_grants SET sealed=NULL,renewal_claimed_until=NULL,ended='provider_refused'
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5
  AND sealed=sqlc.arg(read)::bytea;

-- name: MerchantGrants :many
-- Every sealed generation of one provider account.
SELECT sealed FROM commerce.payment_grants
WHERE provider=$1 AND mode=$2 AND merchant=$3 AND sealed IS NOT NULL;

-- name: EndDeauthorizedGrants :execrows
-- Only the ciphertexts read before the provider confirmed the deauthorization:
-- a generation enrolled since then is not among them.
UPDATE commerce.payment_grants SET sealed=NULL,renewal_claimed_until=NULL,ended='provider_refused'
WHERE provider=$1 AND mode=$2 AND merchant=$3 AND sealed=ANY(sqlc.arg(read)::bytea[]);

-- name: SetCheckoutGrantSelection :execrows
-- The owner's switch works both ways while the grant is live. An ended
-- generation matches no selection, and the table's fence keeps it disabled.
UPDATE commerce.payment_grants SET checkout_selection=sqlc.arg(selection)::text, checkout_publishable_key=sqlc.arg(public_key)::text
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5
  AND (sqlc.arg(selection)::text='disabled' OR
       (sqlc.arg(selection)::text='selected' AND sealed IS NOT NULL AND ended IS NULL AND NOT enrollment_pending));

-- name: ReadCheckoutGrantSelection :one
SELECT checkout_selection FROM commerce.payment_grants
WHERE provider=$1 AND mode=$2 AND generation=$3 AND source=$4 AND merchant=$5;
