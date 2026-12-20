ALTER TABLE `auth_sessions` ADD `csrf_token` text;--> statement-breakpoint
CREATE INDEX `auth_sessions_administrator_id_idx` ON `auth_sessions` (`administrator_id`);--> statement-breakpoint
CREATE TABLE `setup_secret` (
	`id` integer PRIMARY KEY NOT NULL,
	`secret_hash` text NOT NULL,
	`created_at` integer NOT NULL
);--> statement-breakpoint
CREATE INDEX `login_attempts_window_started_at_idx` ON `login_attempts` (`window_started_at`);
