CREATE TABLE `operation_history` (
	`completed_at` integer,
	`created_at` integer NOT NULL,
	`error_message` text,
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`status` text NOT NULL,
	`target` text,
	`title` text NOT NULL,
	`type` text NOT NULL
);
