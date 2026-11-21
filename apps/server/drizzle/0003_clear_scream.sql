CREATE TABLE `library_scan_errors` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`scan_id` integer NOT NULL,
	`relative_path` text NOT NULL,
	`code` text NOT NULL,
	`message` text NOT NULL,
	FOREIGN KEY (`scan_id`) REFERENCES `library_scans`(`id`) ON UPDATE no action ON DELETE cascade
);
--> statement-breakpoint
CREATE INDEX `library_scan_errors_scan_id_idx` ON `library_scan_errors` (`scan_id`);--> statement-breakpoint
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
CREATE INDEX `library_scans_started_at_idx` ON `library_scans` (`started_at`);--> statement-breakpoint
ALTER TABLE `media_files` ADD `discovered_at` integer DEFAULT 0 NOT NULL;--> statement-breakpoint
ALTER TABLE `media_files` ADD `last_seen_at` integer DEFAULT 0 NOT NULL;
