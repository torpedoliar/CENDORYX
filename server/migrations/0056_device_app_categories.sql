-- 0056_device_app_categories.sql — metadata label, launchable, dan kategori untuk Kiosk Builder universal
BEGIN;

ALTER TABLE public.device_app
    ADD COLUMN label text NOT NULL DEFAULT '',
    ADD COLUMN launchable boolean,
    ADD COLUMN categories text[] NOT NULL DEFAULT '{}',
    ADD COLUMN default_categories text[] NOT NULL DEFAULT '{}';

ALTER TABLE public.device_app
    ADD CONSTRAINT device_app_label_len CHECK (char_length(label) <= 200),
    ADD CONSTRAINT device_app_categories_valid CHECK (
        categories <@ ARRAY['camera','gallery','notes','calculator','clock','browser','files']::text[]
        AND cardinality(categories) <= 7
    ),
    ADD CONSTRAINT device_app_default_categories_valid CHECK (
        default_categories <@ ARRAY['camera','gallery','notes','calculator','clock','browser','files']::text[]
        AND cardinality(default_categories) <= 7
    );

-- Membantu agregasi max(reported_at) per device dan pencarian kategori saat preflight/publish.
CREATE INDEX device_app_reported_at_idx
    ON public.device_app (tenant_id, device_id, reported_at DESC);

CREATE INDEX device_app_categories_gin
    ON public.device_app USING gin (categories);

COMMIT;
