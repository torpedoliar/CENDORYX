-- Pilot plan Task 4: Wi-Fi for factory-reset provisioning, per enrollment token. The SSID
-- and the sealed password (wifi_ssid, wifi_password_ciphertext) exist since 0001; the QR
-- also needs the security type and whether the network is hidden.
ALTER TABLE enrollment_token
    ADD COLUMN IF NOT EXISTS wifi_security text CHECK (wifi_security IN ('WPA', 'WEP', 'NONE')),
    ADD COLUMN IF NOT EXISTS wifi_hidden boolean NOT NULL DEFAULT false;

ALTER TABLE enrollment_token DROP CONSTRAINT IF EXISTS enrollment_token_wifi_security_needs_ssid;
ALTER TABLE enrollment_token ADD CONSTRAINT enrollment_token_wifi_security_needs_ssid
    CHECK (wifi_security IS NULL OR wifi_ssid IS NOT NULL);
