import { integer, sqliteTable, text } from 'drizzle-orm/sqlite-core';

export const mediaFiles = sqliteTable('media_files', {
  id: integer('id').primaryKey({
    autoIncrement: true,
  }),
  relativePath: text('relative_path').notNull().unique(),
  displayName: text('display_name').notNull(),
  sizeBytes: integer('size_bytes').notNull(),
  modifiedAt: integer('modified_at', {
    mode: 'timestamp_ms',
  }).notNull(),
});

export const appSettings = sqliteTable('app_settings', {
  id: integer('id').primaryKey(),
  schemaVersion: integer('schema_version').notNull(),
  revision: integer('revision').notNull(),
  scanIntervalSeconds: integer('scan_interval_seconds').notNull(),
});
