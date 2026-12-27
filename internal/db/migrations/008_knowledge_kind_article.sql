ALTER TABLE knowledge DROP CONSTRAINT IF EXISTS knowledge_kind_check;
ALTER TABLE knowledge
	ADD CONSTRAINT knowledge_kind_check
	CHECK (kind = ANY (ARRAY['article'::text, 'history'::text, 'belief'::text, 'ritual'::text, 'practice'::text, 'community'::text]));
