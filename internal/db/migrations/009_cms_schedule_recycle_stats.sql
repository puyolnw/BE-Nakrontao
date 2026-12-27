-- Module 8 completion: scheduled publish, soft-delete recycle bin, and download/map/AR telemetry.

ALTER TABLE knowledge ADD COLUMN IF NOT EXISTS publish_at timestamptz;
ALTER TABLE places    ADD COLUMN IF NOT EXISTS publish_at timestamptz;
ALTER TABLE routes    ADD COLUMN IF NOT EXISTS publish_at timestamptz;
ALTER TABLE events    ADD COLUMN IF NOT EXISTS publish_at timestamptz;
ALTER TABLE shops     ADD COLUMN IF NOT EXISTS publish_at timestamptz;
ALTER TABLE faq       ADD COLUMN IF NOT EXISTS publish_at timestamptz;

ALTER TABLE knowledge ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE places    ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE routes    ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE events    ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE shops     ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE news      ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
ALTER TABLE faq       ADD COLUMN IF NOT EXISTS deleted_at timestamptz;

CREATE TABLE IF NOT EXISTS app_events (
    id         bigserial PRIMARY KEY,
    kind       text NOT NULL CHECK (kind IN ('pwa_install', 'app_download', 'map_click', 'ar_scan', 'route_open', 'qr_view')),
    target     text NOT NULL DEFAULT '',
    lang       text NOT NULL DEFAULT 'th',
    visitor    text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_app_events_created ON app_events(created_at);
CREATE INDEX IF NOT EXISTS idx_app_events_kind ON app_events(kind, created_at);
