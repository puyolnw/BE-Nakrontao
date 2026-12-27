-- Hiding a news item used to erase its date, so showing it again moved it to today.
-- Visibility and date are now separate, like every other content type.
ALTER TABLE news ADD COLUMN published BOOLEAN NOT NULL DEFAULT false;
UPDATE news SET published = (published_at IS NOT NULL);
