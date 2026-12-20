export function readRequestError(
  requestError: unknown,
  fallback: string,
): string {
  return requestError instanceof Error ? requestError.message : fallback;
}
