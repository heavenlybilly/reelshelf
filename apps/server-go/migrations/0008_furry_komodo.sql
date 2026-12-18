CREATE TABLE `download_job_files` (
	`download_hash` text NOT NULL,
	`file_index` integer NOT NULL,
	`name` text NOT NULL,
	`size_bytes` integer NOT NULL,
	`wanted` integer DEFAULT false NOT NULL,
	FOREIGN KEY (`download_hash`) REFERENCES `download_jobs`(`hash`) ON UPDATE no action ON DELETE cascade
);
--> statement-breakpoint
CREATE UNIQUE INDEX `download_job_files_hash_index_unique` ON `download_job_files` (`download_hash`,`file_index`);--> statement-breakpoint
CREATE TABLE `download_jobs` (
	`hash` text PRIMARY KEY NOT NULL,
	`original_title` text NOT NULL,
	`release_year` integer NOT NULL,
	`selected_file_index` integer NOT NULL,
	`selected_file_name` text NOT NULL,
	`status` text DEFAULT 'downloading' NOT NULL,
	`tmdb_id` integer,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);
