CREATE TABLE `media_files` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`relative_path` text NOT NULL,
	`display_name` text NOT NULL,
	`original_file_name` text DEFAULT '' NOT NULL,
	`extension` text DEFAULT '' NOT NULL,
	`structure_status` text DEFAULT 'unmatched' NOT NULL,
	`movie_id` integer,
	`size_bytes` integer NOT NULL,
	`modified_at` integer NOT NULL,
	`original_relative_path` text,
	`trash_relative_path` text,
	`trashed_at` integer,
	`discovered_at` integer DEFAULT 0 NOT NULL,
	`last_seen_at` integer DEFAULT 0 NOT NULL,
	FOREIGN KEY (`movie_id`) REFERENCES `movies`(`id`) ON UPDATE no action ON DELETE set null
);
--> statement-breakpoint
CREATE UNIQUE INDEX `media_files_relative_path_unique` ON `media_files` (`relative_path`);

