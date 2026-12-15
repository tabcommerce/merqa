CREATE TABLE public.storefront_code_injection (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    head_html text NOT NULL DEFAULT '' CHECK (length(head_html) <= 65536),
    body_end_html text NOT NULL DEFAULT '' CHECK (length(body_end_html) <= 65536),
    script_origins text[] NOT NULL DEFAULT '{}',
    connect_origins text[] NOT NULL DEFAULT '{}',
    script_hashes text[] NOT NULL DEFAULT '{}',
    style_hashes text[] NOT NULL DEFAULT '{}',
    revision integer NOT NULL DEFAULT 0 CHECK (revision >= 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid NOT NULL
);

CREATE TRIGGER cdn_purge AFTER INSERT OR UPDATE OR DELETE ON public.storefront_code_injection
  FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
