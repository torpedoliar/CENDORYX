-- Instance admin (pilot plan Task 2): who may change the installation's own settings
-- (SMTP/Telegram transport, session length, sign-in throttling, retention, and later the
-- network, certificates, license and updates). This is installation-wide, so it is not a
-- tenant role: in a partner installation a tenant owner must not reconfigure the server.
--
-- Existing installations: the oldest active owner becomes instance admin, so the first
-- person who set the server up keeps control. New installations get it from the setup wizard.
ALTER TABLE admin_user ADD COLUMN IF NOT EXISTS instance_admin boolean NOT NULL DEFAULT false;

UPDATE admin_user SET instance_admin = true
 WHERE id = (SELECT id FROM admin_user WHERE role = 'owner' AND active ORDER BY created_at, id LIMIT 1)
   AND NOT EXISTS (SELECT 1 FROM admin_user WHERE instance_admin);
