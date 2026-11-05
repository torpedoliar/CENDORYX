-- Site geofence (roadmap T10): a site may carry one circular fence — centre + radius in
-- meters. All three nullable together: a site without coordinates has no fence and the
-- server must never invent one.
ALTER TABLE site ADD COLUMN latitude double precision;
ALTER TABLE site ADD COLUMN longitude double precision;
ALTER TABLE site ADD COLUMN radius_m integer;

ALTER TABLE site ADD CONSTRAINT site_geofence_complete
    CHECK ((latitude IS NULL AND longitude IS NULL AND radius_m IS NULL)
        OR (latitude IS NOT NULL AND longitude IS NOT NULL AND radius_m IS NOT NULL));
ALTER TABLE site ADD CONSTRAINT site_latitude_range CHECK (latitude IS NULL OR (latitude BETWEEN -90 AND 90));
ALTER TABLE site ADD CONSTRAINT site_longitude_range CHECK (longitude IS NULL OR (longitude BETWEEN -180 AND 180));
ALTER TABLE site ADD CONSTRAINT site_radius_sane CHECK (radius_m IS NULL OR radius_m BETWEEN 10 AND 100000);

-- The location event kind joins the outbox whitelist (T10); the payload shape is
-- validated in UploadEvents before anything is stored.
ALTER TABLE device_event DROP CONSTRAINT device_event_kind_check;
ALTER TABLE device_event ADD CONSTRAINT device_event_kind_check
    CHECK (kind IN ('policy_applied', 'agent_lifecycle', 'shift_login', 'shift_logout', 'location'));
