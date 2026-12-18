ALTER TABLE `download_jobs` ADD `completed_at` integer;--> statement-breakpoint
ALTER TABLE `download_jobs` ADD `error_message` text;--> statement-breakpoint
ALTER TABLE `download_jobs` ADD `media_file_id` integer REFERENCES media_files(id);