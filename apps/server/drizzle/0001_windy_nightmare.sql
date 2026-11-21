CREATE TABLE `app_settings` (
	`id` integer PRIMARY KEY NOT NULL,
	`schema_version` integer NOT NULL,
	`revision` integer NOT NULL,
	`scan_interval_seconds` integer NOT NULL
);
