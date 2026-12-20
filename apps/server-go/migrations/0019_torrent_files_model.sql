/*
 * Независимая модель торрент-задач, скачанных файлов, связей и импорта.
 * Аддитивная миграция: прежние таблицы download_jobs/download_job_files и
 * данные медиатеки не изменяются. Физические файлы миграция не затрагивает.
 */
CREATE TABLE `torrent_tasks` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`info_hash` text NOT NULL,
	`name` text NOT NULL,
	`download_dir` text DEFAULT '' NOT NULL,
	`managed` integer DEFAULT true NOT NULL,
	`comment` text,
	`auto_remove_after_complete` integer DEFAULT false NOT NULL,
	`technical_state` text DEFAULT 'unknown' NOT NULL,
	`operation_state` text DEFAULT 'active' NOT NULL,
	`root_identity` text,
	`revision` integer DEFAULT 1 NOT NULL,
	`error_message` text,
	`added_at` integer NOT NULL,
	`last_seen_at` integer,
	`updated_at` integer NOT NULL,
	`removed_at` integer,
	CHECK (`managed` IN (0, 1)),
	CHECK (`auto_remove_after_complete` IN (0, 1)),
	CHECK (`comment` IS NULL OR length(`comment`) <= 500),
	CHECK (`technical_state` IN ('downloading', 'queued', 'verifying', 'seeding', 'stopped', 'error', 'unknown')),
	CHECK (`operation_state` IN ('active', 'pending_add', 'removal_pending', 'removed', 'reconcile_required')),
	CHECK (`revision` >= 1)
);
--> statement-breakpoint
CREATE INDEX `torrent_tasks_info_hash_idx` ON `torrent_tasks` (`info_hash`);
--> statement-breakpoint
CREATE INDEX `torrent_tasks_operation_state_idx` ON `torrent_tasks` (`operation_state`);
--> statement-breakpoint
CREATE UNIQUE INDEX `torrent_tasks_active_managed_hash_unique` ON `torrent_tasks` (`info_hash`)
	WHERE `managed` = 1 AND `removed_at` IS NULL AND `operation_state` <> 'removed';
--> statement-breakpoint
CREATE TABLE `torrent_task_files` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`task_id` integer NOT NULL,
	`file_index` integer NOT NULL,
	`expected_relative_path` text NOT NULL,
	`observed_relative_path` text,
	`size_bytes` integer DEFAULT 0 NOT NULL,
	`wanted` integer DEFAULT false NOT NULL,
	`downloaded_bytes` integer DEFAULT 0 NOT NULL,
	`priority` integer DEFAULT 0 NOT NULL,
	`completeness_state` text DEFAULT 'unverified' NOT NULL,
	`complete_confirmed_at` integer,
	`last_seen_at` integer,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL,
	FOREIGN KEY (`task_id`) REFERENCES `torrent_tasks`(`id`) ON UPDATE no action ON DELETE cascade,
	CHECK (`wanted` IN (0, 1)),
	CHECK (`size_bytes` >= 0),
	CHECK (`downloaded_bytes` >= 0),
	CHECK (`completeness_state` IN ('confirmed_complete', 'known_partial', 'unverified'))
);
--> statement-breakpoint
CREATE UNIQUE INDEX `torrent_task_files_task_index_unique` ON `torrent_task_files` (`task_id`, `file_index`);
--> statement-breakpoint
CREATE INDEX `torrent_task_files_task_id_idx` ON `torrent_task_files` (`task_id`);
--> statement-breakpoint
CREATE TABLE `downloaded_files` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`root_kind` text DEFAULT 'downloads' NOT NULL,
	`relative_path` text NOT NULL,
	`file_type` text DEFAULT 'other' NOT NULL,
	`size_bytes` integer DEFAULT 0 NOT NULL,
	`modified_at` integer NOT NULL,
	`file_identity` text,
	`first_seen_at` integer NOT NULL,
	`last_seen_at` integer NOT NULL,
	`availability_state` text DEFAULT 'present' NOT NULL,
	`completeness_state` text DEFAULT 'unverified' NOT NULL,
	`original_relative_path` text,
	`trash_relative_path` text,
	`trashed_at` integer,
	`movie_hint_title` text,
	`movie_hint_year` integer,
	`movie_hint_tmdb_id` integer,
	`download_comment` text,
	`root_identity` text,
	`version` integer DEFAULT 1 NOT NULL,
	`updated_at` integer NOT NULL,
	CHECK (`root_kind` IN ('downloads')),
	CHECK (`file_type` IN ('video', 'other', 'directory')),
	CHECK (`size_bytes` >= 0),
	CHECK (`availability_state` IN ('present', 'missing', 'storage_unavailable', 'trashed')),
	CHECK (`completeness_state` IN ('confirmed_complete', 'known_partial', 'unverified')),
	CHECK (`download_comment` IS NULL OR length(`download_comment`) <= 500),
	CHECK (`version` >= 1)
);
--> statement-breakpoint
CREATE UNIQUE INDEX `downloaded_files_active_path_unique` ON `downloaded_files` (`root_kind`, `relative_path`)
	WHERE `trashed_at` IS NULL;
--> statement-breakpoint
CREATE INDEX `downloaded_files_file_identity_idx` ON `downloaded_files` (`file_identity`);
--> statement-breakpoint
CREATE INDEX `downloaded_files_availability_idx` ON `downloaded_files` (`availability_state`);
--> statement-breakpoint
CREATE INDEX `downloaded_files_completeness_idx` ON `downloaded_files` (`completeness_state`);
--> statement-breakpoint
CREATE TABLE `torrent_file_links` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`task_id` integer,
	`task_file_id` integer,
	`downloaded_file_id` integer,
	`info_hash` text NOT NULL,
	`task_name` text,
	`file_index` integer,
	`root_kind` text DEFAULT 'downloads' NOT NULL,
	`relative_path` text NOT NULL,
	`file_identity` text,
	`link_kind` text DEFAULT 'path' NOT NULL,
	`confidence` text DEFAULT 'expected' NOT NULL,
	`observed_at` integer NOT NULL,
	FOREIGN KEY (`task_id`) REFERENCES `torrent_tasks`(`id`) ON UPDATE no action ON DELETE set null,
	FOREIGN KEY (`task_file_id`) REFERENCES `torrent_task_files`(`id`) ON UPDATE no action ON DELETE set null,
	FOREIGN KEY (`downloaded_file_id`) REFERENCES `downloaded_files`(`id`) ON UPDATE no action ON DELETE set null,
	CHECK (`root_kind` IN ('downloads', 'media')),
	CHECK (`link_kind` IN ('path', 'hardlink', 'expected_path')),
	CHECK (`confidence` IN ('confirmed', 'expected', 'ambiguous'))
);
--> statement-breakpoint
CREATE INDEX `torrent_file_links_task_id_idx` ON `torrent_file_links` (`task_id`);
--> statement-breakpoint
CREATE INDEX `torrent_file_links_downloaded_file_id_idx` ON `torrent_file_links` (`downloaded_file_id`);
--> statement-breakpoint
CREATE INDEX `torrent_file_links_info_hash_idx` ON `torrent_file_links` (`info_hash`);
--> statement-breakpoint
CREATE INDEX `torrent_file_links_path_idx` ON `torrent_file_links` (`root_kind`, `relative_path`);
--> statement-breakpoint
CREATE TABLE `file_imports` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`source_file_id` integer,
	`source_relative_path` text NOT NULL,
	`source_file_identity` text,
	`source_size_bytes` integer DEFAULT 0 NOT NULL,
	`source_version` integer DEFAULT 1 NOT NULL,
	`source_root_identity` text,
	`target_movie_id` integer,
	`target_media_file_id` integer,
	`target_relative_path` text NOT NULL,
	`target_root_identity` text,
	`state` text DEFAULT 'queued' NOT NULL,
	`phase` text,
	`progress_percent` integer DEFAULT 0 NOT NULL,
	`error_message` text,
	`operation_history_id` integer,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL,
	`started_at` integer,
	`completed_at` integer,
	FOREIGN KEY (`source_file_id`) REFERENCES `downloaded_files`(`id`) ON UPDATE no action ON DELETE set null,
	FOREIGN KEY (`target_movie_id`) REFERENCES `movies`(`id`) ON UPDATE no action ON DELETE set null,
	FOREIGN KEY (`target_media_file_id`) REFERENCES `media_files`(`id`) ON UPDATE no action ON DELETE set null,
	FOREIGN KEY (`operation_history_id`) REFERENCES `operation_history`(`id`) ON UPDATE no action ON DELETE set null,
	CHECK (`source_size_bytes` >= 0),
	CHECK (`source_version` >= 1),
	CHECK (`state` IN ('queued', 'running', 'completed', 'error', 'partial', 'recovery_required', 'cancelled')),
	CHECK (`progress_percent` BETWEEN 0 AND 100)
);
--> statement-breakpoint
CREATE INDEX `file_imports_source_file_id_idx` ON `file_imports` (`source_file_id`);
--> statement-breakpoint
CREATE INDEX `file_imports_state_idx` ON `file_imports` (`state`);
--> statement-breakpoint
CREATE INDEX `file_imports_operation_history_id_idx` ON `file_imports` (`operation_history_id`);
--> statement-breakpoint
CREATE TABLE `download_scans` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`status` text NOT NULL,
	`trigger` text NOT NULL,
	`started_at` integer NOT NULL,
	`completed_at` integer,
	`discovered_files` integer DEFAULT 0 NOT NULL,
	`added_files` integer DEFAULT 0 NOT NULL,
	`changed_files` integer DEFAULT 0 NOT NULL,
	`missing_files` integer DEFAULT 0 NOT NULL,
	`error_count` integer DEFAULT 0 NOT NULL,
	`error_message` text,
	`root_identity` text,
	CHECK (`status` IN ('running', 'completed', 'completed_with_errors', 'failed')),
	CHECK (`trigger` IN ('manual', 'scheduled')),
	CHECK (`discovered_files` >= 0),
	CHECK (`added_files` >= 0),
	CHECK (`changed_files` >= 0),
	CHECK (`missing_files` >= 0),
	CHECK (`error_count` >= 0)
);
--> statement-breakpoint
CREATE INDEX `download_scans_started_at_idx` ON `download_scans` (`started_at`);
--> statement-breakpoint
CREATE TABLE `download_scan_errors` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`scan_id` integer NOT NULL,
	`relative_path` text NOT NULL,
	`code` text NOT NULL,
	`message` text NOT NULL,
	FOREIGN KEY (`scan_id`) REFERENCES `download_scans`(`id`) ON UPDATE no action ON DELETE cascade
);
--> statement-breakpoint
CREATE INDEX `download_scan_errors_scan_id_idx` ON `download_scan_errors` (`scan_id`);
