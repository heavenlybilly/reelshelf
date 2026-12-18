CREATE TABLE `movies` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`backdrop_path` text,
	`imdb_id` text,
	`localized_title` text,
	`metadata_checked_at` integer,
	`metadata_error` text,
	`metadata_match_locked` integer DEFAULT false NOT NULL,
	`metadata_match_status` text DEFAULT 'not_requested' NOT NULL,
	`original_language` text,
	`original_title` text NOT NULL,
	`overview` text,
	`poster_path` text,
	`release_year` integer NOT NULL,
	`runtime_minutes` integer,
	`tmdb_id` integer,
	`vote_average` real,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);
--> statement-breakpoint
CREATE UNIQUE INDEX `movies_title_year_unique` ON `movies` (`original_title`,`release_year`);
--> statement-breakpoint
CREATE UNIQUE INDEX `movies_tmdb_id_unique` ON `movies` (`tmdb_id`);
--> statement-breakpoint
CREATE UNIQUE INDEX `movies_imdb_id_unique` ON `movies` (`imdb_id`);

