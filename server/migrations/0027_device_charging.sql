-- Charging state for the heartbeat (roadmap Fase 1 alerts): a low battery on a docked,
-- charging device is not an attention condition, so the sweeper needs to know the plug
-- state before it raises device.battery_low. Null = not reported by an older agent;
-- the battery alert then stays silent rather than crying wolf.
ALTER TABLE device ADD COLUMN charging boolean;
