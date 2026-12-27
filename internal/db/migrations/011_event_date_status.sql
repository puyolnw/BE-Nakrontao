-- How sure the date is: confirmed (announced), estimated (worked out from custom), pending (only the months are known).
ALTER TABLE events ADD COLUMN IF NOT EXISTS date_status text NOT NULL DEFAULT 'confirmed'
	CHECK (date_status IN ('confirmed', 'estimated', 'pending'));
-- True when no clock time has been announced, so none may be shown.
ALTER TABLE events ADD COLUMN IF NOT EXISTS all_day boolean NOT NULL DEFAULT false;
-- Thai lunar date in words, e.g. {"th": "ขึ้น 15 ค่ำ เดือน 4"}.
ALTER TABLE events ADD COLUMN IF NOT EXISTS lunar jsonb NOT NULL DEFAULT '{}';
