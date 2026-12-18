CREATE TABLE `library_scan_errors` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`scan_id` integer NOT NULL,
	`relative_path` text NOT NULL,
	`code` text NOT NULL,
	`message` text NOT NULL,
	FOREIGN KEY (`scan_id`) REFERENCES `library_scans`(`id`) ON UPDATE no action ON DELETE cascade
);
--> statement-breakpoint
CREATE INDEX `library_scan_errors_scan_id_idx` ON `library_scan_errors` (`scan_id`);

