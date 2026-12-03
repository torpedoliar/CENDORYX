-- 0057_device_agent_capabilities.sql — explicit agent capabilities reported on heartbeat (Kiosk Stage 2)
ALTER TABLE public.device
    ADD COLUMN agent_capabilities text[] NOT NULL DEFAULT '{}';

ALTER TABLE public.device
    ADD CONSTRAINT device_agent_capabilities_valid CHECK (
        cardinality(agent_capabilities) <= 32
        AND array_position(agent_capabilities, NULL::text) IS NULL
    );
