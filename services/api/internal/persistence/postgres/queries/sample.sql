-- name: CanInstallSamples :one
SELECT NOT samples_installed AND NOT EXISTS (SELECT FROM commerce.products) AS eligible FROM stores;

-- name: FinishSampleInstall :exec
UPDATE stores SET samples_installed=true,
 sample_payment=password_enabled AND commerce.checkout_public_tenders()='[]'::jsonb;
