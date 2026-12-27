-- Add multi-image gallery support to Knowledge articles and News posts.
ALTER TABLE knowledge ADD COLUMN IF NOT EXISTS images TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE news      ADD COLUMN IF NOT EXISTS images TEXT[] NOT NULL DEFAULT '{}';
