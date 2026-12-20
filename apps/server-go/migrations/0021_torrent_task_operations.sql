ALTER TABLE torrent_tasks ADD COLUMN rpc_added_at integer;
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN removal_mode text;
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN removal_manifest text;
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN metainfo blob;
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN removal_history_id integer REFERENCES operation_history(id);
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN directory_identity text;
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN download_rate integer NOT NULL DEFAULT 0;
--> statement-breakpoint
ALTER TABLE torrent_tasks ADD COLUMN upload_rate integer NOT NULL DEFAULT 0;
