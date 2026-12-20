import { Type, type Static } from '@sinclair/typebox';
import { Value } from '@sinclair/typebox/value';

export const SettingsSchema = Type.Object({
  downloadsPath: Type.Union([Type.String(), Type.Null()]),
  mediaPath: Type.Union([Type.String(), Type.Null()]),
  schemaVersion: Type.Literal(1),
  revision: Type.Integer({
    minimum: 1,
  }),
  scanIntervalSeconds: Type.Integer({
    minimum: 0,
    maximum: 86400,
  }),
  downloadsScanIntervalSeconds: Type.Integer({
    minimum: 0,
    maximum: 86400,
  }),
});
export type Settings = Static<typeof SettingsSchema>;

export function isSettings(payload: unknown): payload is Settings {
  return Value.Check(SettingsSchema, payload);
}

export const MediaPathInputSchema = Type.Object({
  mediaPath: Type.String({
    maxLength: 4096,
    minLength: 1,
  }),
  revision: Type.Integer({
    minimum: 1,
  }),
});
export type MediaPathInput = Static<typeof MediaPathInputSchema>;

export const DownloadsPathInputSchema = Type.Object({
  downloadsPath: Type.String({
    maxLength: 4096,
    minLength: 1,
  }),
  revision: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadsPathInput = Static<typeof DownloadsPathInputSchema>;

export const DownloadsScanIntervalInputSchema = Type.Object({
  intervalSeconds: Type.Integer({
    minimum: 0,
    maximum: 86400,
  }),
  revision: Type.Integer({
    minimum: 1,
  }),
});
export type DownloadsScanIntervalInput = Static<
  typeof DownloadsScanIntervalInputSchema
>;
