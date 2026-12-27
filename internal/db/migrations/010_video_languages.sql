-- A video can have a Chinese and an English edition. Empty = visitors in that language get video_url.
ALTER TABLE knowledge ADD COLUMN IF NOT EXISTS video_url_zh text NOT NULL DEFAULT '';
ALTER TABLE knowledge ADD COLUMN IF NOT EXISTS video_url_en text NOT NULL DEFAULT '';
ALTER TABLE news      ADD COLUMN IF NOT EXISTS video_url_zh text NOT NULL DEFAULT '';
ALTER TABLE news      ADD COLUMN IF NOT EXISTS video_url_en text NOT NULL DEFAULT '';
