ALTER TABLE `download_jobs` RENAME TO `download_jobs_old`;--> statement-breakpoint
ALTER TABLE `download_job_files` RENAME TO `download_job_files_old`;--> statement-breakpoint
CREATE TABLE `download_jobs` (
	`hash` text PRIMARY KEY NOT NULL,
	`original_title` text NOT NULL,
	`release_year` integer NOT NULL,
	`selected_file_index` integer NOT NULL,
	`selected_file_name` text NOT NULL,
	`status` text DEFAULT 'downloading' NOT NULL,
	`tmdb_id` integer,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL,
	`completed_at` integer,
	`error_message` text,
	`media_file_id` integer,
	`attempt_count` integer DEFAULT 0 NOT NULL,
	`next_attempt_at` integer,
	`import_keep_seeding` integer DEFAULT false NOT NULL,
	FOREIGN KEY (`media_file_id`) REFERENCES `media_files`(`id`) ON UPDATE no action ON DELETE set null
);--> statement-breakpoint
CREATE TABLE `download_job_files` (
	`download_hash` text NOT NULL,
	`file_index` integer NOT NULL,
	`name` text NOT NULL,
	`size_bytes` integer NOT NULL,
	`wanted` integer DEFAULT false NOT NULL,
	FOREIGN KEY (`download_hash`) REFERENCES `download_jobs`(`hash`) ON UPDATE no action ON DELETE cascade
);--> statement-breakpoint
INSERT INTO `download_jobs`
	(`hash`, `original_title`, `release_year`, `selected_file_index`, `selected_file_name`, `status`, `tmdb_id`, `created_at`, `updated_at`, `completed_at`, `error_message`, `media_file_id`, `attempt_count`, `next_attempt_at`, `import_keep_seeding`)
SELECT
	`hash`, `original_title`, `release_year`, `selected_file_index`, `selected_file_name`, `status`, `tmdb_id`, `created_at`, `updated_at`, `completed_at`, `error_message`, `media_file_id`, `attempt_count`, `next_attempt_at`, `import_keep_seeding`
FROM `download_jobs_old`;--> statement-breakpoint
INSERT INTO `download_job_files`
	(`download_hash`, `file_index`, `name`, `size_bytes`, `wanted`)
SELECT
	`download_hash`, `file_index`, `name`, `size_bytes`, `wanted`
FROM `download_job_files_old`;--> statement-breakpoint
DROP TABLE `download_job_files_old`;--> statement-breakpoint
DROP TABLE `download_jobs_old`;--> statement-breakpoint
CREATE UNIQUE INDEX `download_job_files_hash_index_unique` ON `download_job_files` (`download_hash`,`file_index`);
