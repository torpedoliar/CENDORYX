-- Self-update (ADR 0015, roadmap T8): the heartbeat reports the device's numeric agent
-- version code so the server can compare it against the newest stable agent release and
-- flag agent_update_required. The numeric code is the comparison key; version names are
-- for humans. Null until an agent that knows the field reports it (older agents simply
-- never get flagged — additive wire rule, agent-v1 §11).
ALTER TABLE device ADD COLUMN agent_version_code bigint;
