-- Retain historical data and its protective relationships while removing the
-- old download workflow's tables from the active schema. No files are moved.
ALTER TABLE `download_jobs` RENAME TO `legacy_download_jobs`;
--> statement-breakpoint
ALTER TABLE `download_job_files` RENAME TO `legacy_download_job_files`;
--> statement-breakpoint
DROP INDEX `download_job_files_hash_index_unique`;
--> statement-breakpoint
CREATE UNIQUE INDEX `legacy_download_job_files_hash_index_unique`
  ON `legacy_download_job_files` (`download_hash`, `file_index`);
