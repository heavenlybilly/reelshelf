import { index, integer, sqliteTable, text } from 'drizzle-orm/sqlite-core';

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

export const administrators = sqliteTable('administrators', {
  id: integer('id').primaryKey(),
  username: text('username').notNull().unique(),
  passwordHash: text('password_hash').notNull(),
  createdAt: integer('created_at').notNull(),
  updatedAt: integer('updated_at').notNull(),
});

export const authSessions = sqliteTable(
  'auth_sessions',
  {
    id: text('id').primaryKey(),
    administratorId: integer('administrator_id')
      .notNull()
      .references(() => administrators.id, {
        onDelete: 'cascade',
      }),
    tokenHash: text('token_hash').notNull().unique(),
    csrfHash: text('csrf_hash').notNull(),
    createdAt: integer('created_at').notNull(),
    expiresAt: integer('expires_at').notNull(),
    lastSeenAt: integer('last_seen_at').notNull(),
  },
  (table) => [index('auth_sessions_expires_at_idx').on(table.expiresAt)],
);

export const loginAttempts = sqliteTable('login_attempts', {
  key: text('key').primaryKey(),
  failures: integer('failures').notNull(),
  windowStartedAt: integer('window_started_at').notNull(),
  blockedUntil: integer('blocked_until'),
});
