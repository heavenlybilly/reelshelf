import {
  index,
  integer,
  real,
  sqliteTable,
  text,
  uniqueIndex,
} from 'drizzle-orm/sqlite-core';

export const movies = sqliteTable(
  'movies',
  {
    backdropPath: text('backdrop_path'),
    id: integer('id').primaryKey({
      autoIncrement: true,
    }),
    imdbId: text('imdb_id'),
    localizedTitle: text('localized_title'),
    metadataCheckedAt: integer('metadata_checked_at'),
    metadataError: text('metadata_error'),
    metadataMatchLocked: integer('metadata_match_locked', {
      mode: 'boolean',
    })
      .notNull()
      .default(false),
    metadataMatchStatus: text('metadata_match_status')
      .notNull()
      .default('not_requested'),
    originalLanguage: text('original_language'),
    originalTitle: text('original_title').notNull(),
    overview: text('overview'),
    posterPath: text('poster_path'),
    releaseYear: integer('release_year').notNull(),
    runtimeMinutes: integer('runtime_minutes'),
    tmdbId: integer('tmdb_id'),
    voteAverage: real('vote_average'),
    createdAt: integer('created_at').notNull(),
    updatedAt: integer('updated_at').notNull(),
  },
  (table) => [
    uniqueIndex('movies_title_year_unique').on(
      table.originalTitle,
      table.releaseYear,
    ),
    uniqueIndex('movies_tmdb_id_unique').on(table.tmdbId),
    uniqueIndex('movies_imdb_id_unique').on(table.imdbId),
  ],
);

export const mediaFiles = sqliteTable('media_files', {
  id: integer('id').primaryKey({
    autoIncrement: true,
  }),
  relativePath: text('relative_path').notNull().unique(),
  displayName: text('display_name').notNull(),
  originalFileName: text('original_file_name').notNull().default(''),
  extension: text('extension').notNull().default(''),
  structureStatus: text('structure_status').notNull().default('unmatched'),
  movieId: integer('movie_id').references(() => movies.id, {
    onDelete: 'set null',
  }),
  sizeBytes: integer('size_bytes').notNull(),
  modifiedAt: integer('modified_at', {
    mode: 'timestamp_ms',
  }).notNull(),
  originalRelativePath: text('original_relative_path'),
  trashRelativePath: text('trash_relative_path'),
  trashedAt: integer('trashed_at'),
  discoveredAt: integer('discovered_at').notNull().default(0),
  lastSeenAt: integer('last_seen_at').notNull().default(0),
});

export const libraryScans = sqliteTable(
  'library_scans',
  {
    id: integer('id').primaryKey({
      autoIncrement: true,
    }),
    status: text('status').notNull(),
    trigger: text('trigger').notNull(),
    startedAt: integer('started_at').notNull(),
    completedAt: integer('completed_at'),
    addedFiles: integer('added_files').notNull(),
    changedFiles: integer('changed_files').notNull(),
    removedFiles: integer('removed_files').notNull(),
    discoveredFiles: integer('discovered_files').notNull(),
    errorCount: integer('error_count').notNull(),
    errorMessage: text('error_message'),
  },
  (table) => [index('library_scans_started_at_idx').on(table.startedAt)],
);

export const libraryScanErrors = sqliteTable(
  'library_scan_errors',
  {
    id: integer('id').primaryKey({
      autoIncrement: true,
    }),
    scanId: integer('scan_id')
      .notNull()
      .references(() => libraryScans.id, {
        onDelete: 'cascade',
      }),
    relativePath: text('relative_path').notNull(),
    code: text('code').notNull(),
    message: text('message').notNull(),
  },
  (table) => [index('library_scan_errors_scan_id_idx').on(table.scanId)],
);

export const appSettings = sqliteTable('app_settings', {
  id: integer('id').primaryKey(),
  mediaPath: text('media_path'),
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
