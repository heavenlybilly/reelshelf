CREATE TABLE `movies` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`original_title` text NOT NULL,
	`release_year` integer NOT NULL,
	`tmdb_id` integer,
	`imdb_id` text,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);
--> statement-breakpoint
CREATE UNIQUE INDEX `movies_title_year_unique` ON `movies` (`original_title`,`release_year`);--> statement-breakpoint
CREATE UNIQUE INDEX `movies_tmdb_id_unique` ON `movies` (`tmdb_id`);--> statement-breakpoint
CREATE UNIQUE INDEX `movies_imdb_id_unique` ON `movies` (`imdb_id`);--> statement-breakpoint
ALTER TABLE `media_files` ADD `original_file_name` text DEFAULT '' NOT NULL;--> statement-breakpoint
ALTER TABLE `media_files` ADD `extension` text DEFAULT '' NOT NULL;--> statement-breakpoint
ALTER TABLE `media_files` ADD `structure_status` text DEFAULT 'unmatched' NOT NULL;--> statement-breakpoint
ALTER TABLE `media_files` ADD `movie_id` integer REFERENCES movies(id);