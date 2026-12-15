-- Bounces and complaints (notifications.md "Bounces and complaints"): the addresses the store's email
-- provider reported as permanently bouncing or as complaining, and the provider webhook's signing secret.
CREATE TABLE public.email_suppressions (
    address text NOT NULL,
    reason text NOT NULL,
    provider text DEFAULT 'resend'::text NOT NULL,
    provider_event_id text DEFAULT ''::text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT email_suppressions_pkey PRIMARY KEY (address),
    CONSTRAINT email_suppressions_address_check CHECK (address = lower(address) AND length(address) >= 3 AND length(address) <= 320 AND strpos(address, '@') > 1),
    CONSTRAINT email_suppressions_reason_check CHECK (reason = ANY (ARRAY['bounced'::text, 'complained'::text])),
    CONSTRAINT email_suppressions_provider_check CHECK (provider = 'resend'::text),
    CONSTRAINT email_suppressions_text_check CHECK (length(provider_event_id) <= 200 AND length(detail) <= 200)
);

CREATE TABLE public.email_feedback_settings (
    singleton boolean DEFAULT true NOT NULL,
    sealed_secret bytea NOT NULL,
    last_event_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT email_feedback_settings_pkey PRIMARY KEY (singleton),
    CONSTRAINT email_feedback_settings_singleton_check CHECK (singleton)
);

ALTER TABLE public.notification_deliveries ADD COLUMN feedback text DEFAULT ''::text NOT NULL,
    ADD CONSTRAINT notification_deliveries_feedback_check CHECK (feedback = ANY (ARRAY[''::text, 'bounced'::text, 'complained'::text]));
