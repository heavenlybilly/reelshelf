CREATE TABLE `media_files` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`relative_path` text NOT NULL,
	`display_name` text NOT NULL,
	`size_bytes` integer NOT NULL,
	`modified_at` integer NOT NULL
);
--> statement-breakpoint
CREATE UNIQUE INDEX `media_files_relative_path_unique` ON `media_files` (`relative_path`);