\getenv runtime_password RUNTIME_PASSWORD
\getenv payment_password PAYMENT_PASSWORD
CREATE ROLE mq_api;
CREATE ROLE mq_jobs;
CREATE ROLE mq_storefront;
CREATE ROLE mq_runtime LOGIN PASSWORD :'runtime_password' IN ROLE mq_api, mq_jobs, mq_storefront;
CREATE ROLE mq_payments LOGIN PASSWORD :'payment_password';
-- pg_dump does not include cluster roles. A clean restore needs this function owner.
CREATE ROLE merqa_runtime_fencer NOLOGIN NOSUPERUSER;
GRANT pg_read_all_stats, pg_signal_backend TO merqa_runtime_fencer;
