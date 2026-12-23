ALTER TABLE file_imports ADD preview_json text;
--> statement-breakpoint
ALTER TABLE file_imports ADD target_file_identity text;
--> statement-breakpoint
ALTER TABLE file_imports ADD temporary_path text;
--> statement-breakpoint
ALTER TABLE file_imports ADD temporary_identity text;
--> statement-breakpoint
ALTER TABLE file_imports ADD attempt_count integer NOT NULL DEFAULT 0;
--> statement-breakpoint
CREATE UNIQUE INDEX file_imports_active_source_idx ON file_imports(source_file_id) WHERE state IN ('queued','running','partial','recovery_required');
--> statement-breakpoint
CREATE UNIQUE INDEX file_imports_active_target_idx ON file_imports(target_relative_path COLLATE NOCASE) WHERE state IN ('queued','running','partial','recovery_required');
--> statement-breakpoint
CREATE TABLE file_import_attempts (
 import_id integer NOT NULL REFERENCES file_imports(id) ON DELETE CASCADE,
 attempt integer NOT NULL,
 started_at integer NOT NULL,
 completed_at integer,
 status text NOT NULL CHECK(status IN ('running','completed','error','interrupted')),
 error_message text,
 PRIMARY KEY(import_id,attempt)
);
