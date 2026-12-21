/*
 * Аддитивные атрибуты намерения операций со скачанными файлами.
 * Прежние column-ы operation_history и библиотечные операции не изменяются.
 */
ALTER TABLE `operation_history` ADD `downloaded_file_id` integer;
--> statement-breakpoint
ALTER TABLE `operation_history` ADD `root_kind` text;
--> statement-breakpoint
ALTER TABLE `operation_history` ADD `expected_version` integer;
--> statement-breakpoint
ALTER TABLE `operation_history` ADD `root_identity` text;
--> statement-breakpoint
CREATE INDEX `operation_history_downloaded_file_idx` ON `operation_history` (`downloaded_file_id`);
