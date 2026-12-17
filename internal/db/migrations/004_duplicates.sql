-- the same clip posted on several platforms shows as one card
ALTER TABLE media_items
  ADD COLUMN thumb_hash BIGINT,                 -- DHash of the local cover
  ADD COLUMN dup_of BIGINT REFERENCES media_items(id) ON DELETE SET NULL, -- first post of the group
  ADD COLUMN dup_checked BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN dup_locked BOOLEAN NOT NULL DEFAULT false; -- user said "not the same clip"
CREATE INDEX media_items_dup_of ON media_items (dup_of) WHERE dup_of IS NOT NULL;
CREATE INDEX media_items_dup_unchecked ON media_items (id) WHERE NOT dup_checked;
