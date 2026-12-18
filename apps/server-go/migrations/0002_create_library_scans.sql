CREATE TABLE `library_scans` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`status` text NOT NULL,
	`trigger` text NOT NULL,
	`started_at` integer NOT NULL,
	`completed_at` integer,
	`added_files` integer NOT NULL,
	`changed_files` integer NOT NULL,
	`removed_files` integer NOT NULL,
	`discovered_files` integer NOT NULL,
	`error_count` integer NOT NULL,
	`error_message` text
);
--> statement-breakpoint
CREATE INDEX `library_scans_started_at_idx` ON `library_scans` (`started_at`);

