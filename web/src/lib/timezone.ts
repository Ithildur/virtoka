let timezone = "UTC";

export function panelTimeZone() { return timezone; }

export function validGuestTimeZone(value: string) {
  const zone = value.trim();
  if (!zone) return true;
  if (!/^[a-zA-Z][a-zA-Z0-9_+./-]{0,63}$/.test(zone)) return false;
  try { new Intl.DateTimeFormat("en", { timeZone: zone }); return true; } catch { return false; }
}

function localFormatter(timeZone: string) {
  return new Intl.DateTimeFormat("en-CA", {
    timeZone, year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", hourCycle: "h23",
  });
}

let localTime = localFormatter(timezone);

export function setPanelTimeZone(value: string) {
  if (value === timezone) return;
  try {
    localTime = localFormatter(value);
    timezone = value;
  } catch { /* Keep the last valid setting. */ }
}

function parts(date: Date): number[] {
  const fields = localTime.formatToParts(date);
  return ["year", "month", "day", "hour", "minute"].map(key => Number(fields.find(field => field.type === key)?.value));
}

export function formatLocalDateTime(date: Date): string {
  if (!Number.isFinite(date.getTime())) return "";
  const [year, month, day, hour, minute] = parts(date);
  return `${year}-${String(month).padStart(2, "0")}-${String(day).padStart(2, "0")}T${String(hour).padStart(2, "0")}:${String(minute).padStart(2, "0")}`;
}

export function parseLocalDateTime(value: string): Date {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(value);
  if (!match) return new Date(NaN);
  const [year, month, day, hour, minute] = match.slice(1).map(Number);
  const wanted = Date.UTC(year, month - 1, day, hour, minute);
  let instant = wanted;
  for (let i = 0; i < 4; i++) {
    const [y, m, d, h, min] = parts(new Date(instant));
    const delta = wanted - Date.UTC(y, m - 1, d, h, min);
    if (!delta) break;
    instant += delta;
  }
  const date = new Date(instant);
  return formatLocalDateTime(date) === value ? date : new Date(NaN);
}

// Keep the exact instant when a minute-resolution field has not changed.
export function parseLocalTimestamp(value: string, original?: string): string | null {
  if (original && formatLocalDateTime(new Date(original)) === value) return original;
  const date = parseLocalDateTime(value);
  return Number.isFinite(date.getTime()) ? date.toISOString() : null;
}

export function formatScheduleTime(utcMinute: number) {
  const now = new Date();
  const next = new Date(now);
  next.setUTCHours(0, utcMinute, 0, 0);
  if (next < now) next.setUTCDate(next.getUTCDate() + 1);
  return formatLocalDateTime(next).slice(-5);
}

export function parseScheduleTime(value: string) {
  if (!/^\d{2}:\d{2}$/.test(value)) return null;
  const now = new Date();
  const [year, month, day] = parts(now);
  const today = formatLocalDateTime(now).slice(0, 10);
  const tomorrow = new Date(Date.UTC(year, month - 1, day + 1)).toISOString().slice(0, 10);
  for (const date of [today, tomorrow]) {
    const next = parseLocalDateTime(`${date}T${value}`);
    if (next >= now) return next.getUTCHours() * 60 + next.getUTCMinutes();
  }
  return null;
}
