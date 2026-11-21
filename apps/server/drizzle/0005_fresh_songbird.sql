ALTER TABLE `movies` ADD `metadata_match_status` text DEFAULT 'not_requested' NOT NULL;--> statement-breakpoint
ALTER TABLE `movies` ADD `metadata_match_locked` integer DEFAULT false NOT NULL;--> statement-breakpoint
ALTER TABLE `movies` ADD `metadata_checked_at` integer;--> statement-breakpoint
ALTER TABLE `movies` ADD `metadata_error` text;
--> statement-breakpoint
UPDATE `movies`
SET `metadata_match_status` = 'matched',
    `metadata_match_locked` = true,
    `metadata_checked_at` = `updated_at`
WHERE `tmdb_id` IS NOT NULL OR `imdb_id` IS NOT NULL;
