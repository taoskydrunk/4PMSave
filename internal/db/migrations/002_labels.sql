-- labels group saved clips (like folders, but a clip can have several)
CREATE TABLE labels (
  id BIGSERIAL PRIMARY KEY,
  user_id BIGINT NOT NULL DEFAULT 1 REFERENCES users(id),
  name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX labels_unique ON labels (user_id, lower(name));

CREATE TABLE item_labels (
  item_id BIGINT NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  label_id BIGINT NOT NULL REFERENCES labels(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (item_id, label_id)
);
CREATE INDEX item_labels_label ON item_labels (label_id);

CREATE INDEX media_items_author ON media_items (platform, lower(author));
