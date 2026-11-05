-- Central authority schema (roadmap T11, ADR 0050): one database per Central deployment.
-- A distribution server registers once, phones home telemetry, and receives Ed25519
-- licenses this database's authority key signs. This table set is intentionally tiny:
-- monitoring + issuing is the surface; billing stays with the payment provider.
CREATE TABLE central_instance (
    id uuid PRIMARY KEY,
    name text NOT NULL CHECK (length(btrim(name)) > 0),
    platform text NOT NULL CHECK (platform IN ('saas', 'onprem')),
    region text NOT NULL DEFAULT '',
    registration_key_hash text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE central_telemetry (
    instance_id uuid NOT NULL REFERENCES central_instance(id) ON DELETE CASCADE,
    reported_at timestamptz NOT NULL,
    seats_used integer NOT NULL CHECK (seats_used >= 0),
    device_count integer NOT NULL CHECK (device_count >= 0),
    agent_version text NOT NULL DEFAULT '',
    license_state text NOT NULL DEFAULT 'unlicensed',
    PRIMARY KEY (instance_id, reported_at)
);

CREATE INDEX central_telemetry_latest_idx ON central_telemetry (instance_id, reported_at DESC);
