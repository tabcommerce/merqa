-- previous-release: docs/plan/2026-12-11-remove-code-injection.md
-- The owner removed storefront code injection before Merqa was released: the
-- theme already carries the store's own head and body markup, and tracking
-- scripts get their own plan. A server built before this reads the table on
-- every storefront page, so upgrade the binary together with the schema.
DROP TABLE public.storefront_code_injection;
