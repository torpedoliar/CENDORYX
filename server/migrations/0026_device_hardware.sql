-- Device hardware facts (roadmap Fase 1 "inventaris perangkat lengkap").
-- Written from the enrollment facts and refreshed by the heartbeat (OTA updates change
-- os_version/security_patch; the battery cycle count is the rugged-battery health signal).
-- Every column is nullable: a device that cannot read a fact never overwrites the last
-- known value, and older agents simply never fill the new columns.
ALTER TABLE device ADD COLUMN manufacturer text;
ALTER TABLE device ADD COLUMN model text;
ALTER TABLE device ADD COLUMN os_version text;
ALTER TABLE device ADD COLUMN sdk_int integer;
ALTER TABLE device ADD COLUMN security_patch text;
ALTER TABLE device ADD COLUMN battery_cycle_count integer;

-- Bounded shapes, same discipline as the rest of the row: a heartbeat cannot smuggle an
-- unbounded string into the read model.
ALTER TABLE device ADD CONSTRAINT device_os_version_len CHECK (char_length(os_version) <= 64);
ALTER TABLE device ADD CONSTRAINT device_security_patch_len CHECK (char_length(security_patch) <= 32);
ALTER TABLE device ADD CONSTRAINT device_manufacturer_len CHECK (char_length(manufacturer) <= 64);
ALTER TABLE device ADD CONSTRAINT device_model_len CHECK (char_length(model) <= 64);
ALTER TABLE device ADD CONSTRAINT device_battery_cycle_positive CHECK (battery_cycle_count IS NULL OR battery_cycle_count >= 0);
ALTER TABLE device ADD CONSTRAINT device_sdk_int_sane CHECK (sdk_int IS NULL OR sdk_int BETWEEN 26 AND 99);
