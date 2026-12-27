-- Lets a save notice that somebody else changed the same question in the meantime.
ALTER TABLE faq ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
