-- A cancelled ceremony stays on the calendar on its old date, marked as cancelled, so visitors who planned to come can see it.
ALTER TABLE events ADD COLUMN IF NOT EXISTS cancelled boolean NOT NULL DEFAULT false;
