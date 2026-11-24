-- Identity and network inventory (pilot plan Task 19). Refreshed by every heartbeat; every
-- column is nullable so a device that cannot read a fact (no SIM, no Wi-Fi, location off)
-- never erases the last known value, and older agents simply never fill them.
ALTER TABLE device ADD COLUMN imei text;
ALTER TABLE device ADD COLUMN meid text;
ALTER TABLE device ADD COLUMN wifi_mac text;
ALTER TABLE device ADD COLUMN wifi_ssid text;
ALTER TABLE device ADD COLUMN ip_address text;
ALTER TABLE device ADD COLUMN carrier text;
ALTER TABLE device ADD COLUMN signal_dbm integer;

-- Same bounded-shape discipline as migration 0026; the API validates the exact formats.
ALTER TABLE device ADD CONSTRAINT device_imei_shape CHECK (imei ~ '^[0-9]{14,16}$');
ALTER TABLE device ADD CONSTRAINT device_meid_shape CHECK (meid ~ '^[0-9A-F]{14}$');
ALTER TABLE device ADD CONSTRAINT device_wifi_mac_shape CHECK (wifi_mac ~ '^([0-9a-f]{2}:){5}[0-9a-f]{2}$');
ALTER TABLE device ADD CONSTRAINT device_wifi_ssid_len CHECK (char_length(wifi_ssid) <= 64);
ALTER TABLE device ADD CONSTRAINT device_ip_address_len CHECK (char_length(ip_address) <= 45);
ALTER TABLE device ADD CONSTRAINT device_carrier_len CHECK (char_length(carrier) <= 64);
ALTER TABLE device ADD CONSTRAINT device_signal_dbm_range CHECK (signal_dbm BETWEEN -150 AND 0);
-- ponytail: no index for the ?q= substring search; a 4000-device tenant lists in ~90 ms
-- (Task 18). Add a pg_trgm GIN index on imei/wifi_mac if a tenant grows past that.
