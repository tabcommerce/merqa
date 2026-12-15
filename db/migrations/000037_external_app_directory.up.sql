CREATE TABLE external_app_directory (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    sequence bigint NOT NULL CHECK (sequence > 0),
    accepted_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
