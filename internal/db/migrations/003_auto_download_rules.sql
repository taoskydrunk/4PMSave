-- rules for auto-download: which media to take and how old a post may be
ALTER TABLE watches
  ADD COLUMN auto_media TEXT NOT NULL DEFAULT 'all' CHECK (auto_media IN ('all', 'video', 'image')),
  ADD COLUMN auto_max_age_days INT NOT NULL DEFAULT 0 CHECK (auto_max_age_days BETWEEN 0 AND 3650); -- 0 = any age

ALTER TABLE sync_runs ADD COLUMN auto_queued INT NOT NULL DEFAULT 0;
