BEGIN;
CREATE TABLE public.pilot_reset_incident (
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE CASCADE,
    id uuid NOT NULL,
    device_id uuid NOT NULL,
    occurred_at timestamptz NOT NULL,
    classification text NOT NULL CHECK (classification IN ('agent_bug', 'not_agent_bug', 'unclassified')),
    ticket_ref text NOT NULL DEFAULT '' CHECK (char_length(ticket_ref) <= 128),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, device_id) REFERENCES public.device(tenant_id, id)
);
CREATE INDEX pilot_reset_by_time ON public.pilot_reset_incident (tenant_id, occurred_at);
CREATE TABLE public.pilot_reset_review (
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE CASCADE,
    from_day date NOT NULL,
    to_day date NOT NULL CHECK (to_day >= from_day),
    time_zone text NOT NULL,
    reviewed_at timestamptz NOT NULL,
    reviewer text NOT NULL,
    PRIMARY KEY (tenant_id, from_day, to_day, time_zone)
);
ALTER TABLE public.pilot_reset_incident ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.pilot_reset_review ENABLE ROW LEVEL SECURITY;
CREATE POLICY pilot_reset_incident_scope ON public.pilot_reset_incident
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY pilot_reset_review_scope ON public.pilot_reset_review
    USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app') THEN
        GRANT SELECT, INSERT, UPDATE ON public.pilot_reset_incident TO cendoryx_app;
        GRANT SELECT, INSERT, UPDATE, DELETE ON public.pilot_reset_review TO cendoryx_app;
    END IF;
END $$;
COMMIT;
