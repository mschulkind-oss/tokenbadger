export const DEFAULT_TIMEZONE = "America/New_York";

// Presentation uses New York time, independent of the browser's local timezone.
// Stored/API timestamps remain absolute instants; explicit formatter overrides work.
export function dateTimeFormatter(options: Intl.DateTimeFormatOptions) {
  return new Intl.DateTimeFormat("en-US", {
    timeZone: DEFAULT_TIMEZONE,
    ...options,
  });
}
