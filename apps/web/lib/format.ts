/** Formatters shared by every screen. Dates show in India Standard Time. */

export const TIME_ZONE = "Asia/Kolkata";

const numberFormat = new Intl.NumberFormat("en-IN");
const compactFormat = new Intl.NumberFormat("en-IN", {
  notation: "compact",
  maximumFractionDigits: 1,
});

export function formatNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(value)) return "-";
  return numberFormat.format(value);
}

export function formatCompact(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(value)) return "-";
  return compactFormat.format(value);
}

/** US dollars; small LLM amounts keep 4 decimals ($0.0012). */
export function formatUsd(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(value)) return "-";
  const digits = value !== 0 && Math.abs(value) < 0.01 ? 4 : 2;
  return `$${value.toFixed(digits)}`;
}

/** 0.857 → "86%". */
export function formatPercent(
  value: number | null | undefined,
  digits = 0,
): string {
  if (value === null || value === undefined || Number.isNaN(value)) return "-";
  return `${(value * 100).toFixed(digits)}%`;
}

/** Confidence 0..1 → "0.86". */
export function formatConfidence(value: number | null | undefined): string {
  if (value === null || value === undefined || Number.isNaN(value)) return "-";
  return value.toFixed(2);
}

function toDate(value: string | Date): Date | null {
  const date = value instanceof Date ? value : new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

/** "10 Dec 2026, 14:05" in IST. */
export function formatDateTime(value: string | Date | null | undefined): string {
  if (!value) return "-";
  const date = toDate(value);
  if (!date) return "-";
  return new Intl.DateTimeFormat("en-IN", {
    timeZone: TIME_ZONE,
    day: "numeric",
    month: "short",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(date);
}

/** "10 Dec" in IST, or with the year when asked. */
export function formatDate(
  value: string | Date | null | undefined,
  withYear = false,
): string {
  if (!value) return "-";
  const date = toDate(value);
  if (!date) return "-";
  return new Intl.DateTimeFormat("en-IN", {
    timeZone: TIME_ZONE,
    day: "numeric",
    month: "short",
    ...(withYear ? { year: "numeric" } : {}),
  }).format(date);
}

/** "14:05:09" in IST. */
export function formatClock(value: string | Date | null | undefined): string {
  if (!value) return "-";
  const date = toDate(value);
  if (!date) return "-";
  return new Intl.DateTimeFormat("en-IN", {
    timeZone: TIME_ZONE,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  }).format(date);
}

/** "3 min ago", "in 2 h", "just now". */
export function formatRelative(
  value: string | Date | null | undefined,
  now: Date = new Date(),
): string {
  if (!value) return "-";
  const date = toDate(value);
  if (!date) return "-";
  const seconds = Math.round((date.getTime() - now.getTime()) / 1000);
  const abs = Math.abs(seconds);
  if (abs < 45) return "just now";
  let text: string;
  if (abs < 3600) text = `${Math.max(1, Math.round(abs / 60))} min`;
  else if (abs < 86_400) text = `${Math.round(abs / 3600)} h`;
  else if (abs < 31_536_000) text = `${Math.round(abs / 86_400)} d`;
  else text = `${Math.round(abs / 31_536_000)} y`;
  return seconds < 0 ? `${text} ago` : `in ${text}`;
}

/** Elapsed time between two timestamps: "1 min 05 s", "42 s". */
export function formatDuration(
  start: string | null | undefined,
  end: string | null | undefined,
): string {
  if (!start || !end) return "-";
  const a = toDate(start);
  const b = toDate(end);
  if (!a || !b) return "-";
  const total = Math.max(0, Math.round((b.getTime() - a.getTime()) / 1000));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const seconds = total % 60;
  if (hours > 0) return `${hours} h ${String(minutes).padStart(2, "0")} min`;
  if (minutes > 0) return `${minutes} min ${String(seconds).padStart(2, "0")} s`;
  return `${seconds} s`;
}

/** The hostname without "www.", for link badges. */
export function domainOf(url: string | null | undefined): string {
  if (!url) return "";
  try {
    return new URL(url).hostname.replace(/^www\./, "");
  } catch {
    return "";
  }
}

/** Human labels for API enums. */
export const PLATFORM_LABEL: Record<string, string> = {
  youtube: "YouTube",
  instagram: "Instagram",
  reddit: "Reddit",
};

export function platformLabel(platform: string | null | undefined): string {
  if (!platform) return "-";
  return PLATFORM_LABEL[platform] ?? platform;
}

/** "ig_account" → "Ig account", "job_status" → "Job status". */
export function humanize(value: string | null | undefined): string {
  if (!value) return "";
  const text = value.replace(/_/g, " ");
  return text.charAt(0).toUpperCase() + text.slice(1);
}
