CREATE TABLE `app_settings` (
	`downloads_path` text,
	`id` integer PRIMARY KEY NOT NULL,
	`media_path` text,
	`schema_version` integer NOT NULL,
	`revision` integer NOT NULL,
	`scan_interval_seconds` integer NOT NULL
);

