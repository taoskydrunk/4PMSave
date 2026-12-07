CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  email TEXT
);
INSERT INTO users (id) VALUES (1);

CREATE TABLE media_items (
  id BIGSERIAL PRIMARY KEY,
  platform TEXT NOT NULL,
  external_id TEXT NOT NULL,
  url TEXT NOT NULL,
  media_type TEXT NOT NULL DEFAULT 'video',
  caption TEXT NOT NULL DEFAULT '',
  author TEXT NOT NULL DEFAULT '',
  hashtags TEXT[] NOT NULL DEFAULT '{}',   -- stored lower-case
  posted_at TIMESTAMPTZ,
  thumb_url TEXT NOT NULL DEFAULT '',
  thumb_path TEXT NOT NULL DEFAULT '',     -- local copy; remote cover links expire
  media_urls TEXT[] NOT NULL DEFAULT '{}',
  first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  fetched_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (platform, external_id)
);
CREATE INDEX media_items_posted ON media_items (posted_at DESC);
CREATE INDEX media_items_hashtags ON media_items USING GIN (hashtags);

CREATE TABLE watches (
  id BIGSERIAL PRIMARY KEY,
  user_id BIGINT NOT NULL DEFAULT 1 REFERENCES users(id),
  platform TEXT NOT NULL,
  query TEXT NOT NULL,                     -- '#tag' or keywords, as typed (trimmed)
  interval_minutes INT NOT NULL DEFAULT 360 CHECK (interval_minutes >= 15),
  max_items INT NOT NULL DEFAULT 30 CHECK (max_items BETWEEN 1 AND 500),
  enabled BOOLEAN NOT NULL DEFAULT true,
  auto_download BOOLEAN NOT NULL DEFAULT false,
  next_run_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_run_at TIMESTAMPTZ,
  last_status TEXT NOT NULL DEFAULT 'never', -- never | running | ok | failed
  last_error TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX watches_unique ON watches (user_id, platform, lower(query));

CREATE TABLE watch_items (
  watch_id BIGINT NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
  item_id BIGINT NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (watch_id, item_id)
);

CREATE TABLE sync_runs (
  id BIGSERIAL PRIMARY KEY,
  watch_id BIGINT NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
  started_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  finished_at TIMESTAMPTZ,
  status TEXT NOT NULL DEFAULT 'running',  -- running | ok | failed
  found INT NOT NULL DEFAULT 0,
  new_count INT NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sync_runs_watch ON sync_runs (watch_id, started_at DESC);

CREATE TABLE saves (
  id BIGSERIAL PRIMARY KEY,
  user_id BIGINT NOT NULL DEFAULT 1 REFERENCES users(id),
  item_id BIGINT NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  target TEXT NOT NULL,
  status TEXT NOT NULL,
  file_path TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (user_id, item_id, target)
);
