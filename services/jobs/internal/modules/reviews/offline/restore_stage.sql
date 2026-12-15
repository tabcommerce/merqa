
CREATE TEMP TABLE review_exit_rows (
    section text NOT NULL,
    payload text NOT NULL CHECK (payload IS JSON OBJECT WITH UNIQUE KEYS)
) ON COMMIT DROP;
