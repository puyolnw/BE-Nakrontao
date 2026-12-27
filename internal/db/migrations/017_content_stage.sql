-- Why an item is not on the public site: draft, awaiting review, hidden, or ended. Articles already
-- had a status column; the other types only had published yes/no.
ALTER TABLE knowledge DROP CONSTRAINT IF EXISTS knowledge_status_check;
ALTER TABLE knowledge ADD CONSTRAINT knowledge_status_check CHECK (status IN ('draft', 'review', 'published', 'hidden', 'ended'));
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['places', 'routes', 'events', 'shops', 'news', 'faq'] LOOP
        EXECUTE format('ALTER TABLE %I ADD COLUMN stage text NOT NULL DEFAULT ''draft'' CHECK (stage IN (''draft'', ''review'', ''hidden'', ''ended''))', t);
    END LOOP;
END $$;
