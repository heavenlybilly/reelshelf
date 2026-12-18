ALTER TABLE `download_jobs` ADD `attempt_count` integer DEFAULT 0 NOT NULL;--> statement-breakpoint
ALTER TABLE `download_jobs` ADD `next_attempt_at` integer;