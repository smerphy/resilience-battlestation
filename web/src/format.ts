const dateFormat = new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric" });
const dateTimeFormat = new Intl.DateTimeFormat("en-GB", {
  day: "numeric",
  month: "short",
  year: "numeric",
  hour: "2-digit",
  minute: "2-digit",
});
const number = new Intl.NumberFormat("en-GB");
const money = new Intl.NumberFormat("en-GB", {
  style: "currency",
  currency: "GBP",
  notation: "compact",
  maximumFractionDigits: 1,
});

export function formatDate(iso?: string): string {
  return iso ? dateFormat.format(new Date(iso)) : "";
}

export function formatDateTime(iso?: string): string {
  return iso ? dateTimeFormat.format(new Date(iso)) : "";
}

export function formatDuration(seconds: number): string {
  const parts: string[] = [];
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const rest = Math.round(seconds % 60);
  if (days) parts.push(`${days} ${days === 1 ? "day" : "days"}`);
  if (hours) parts.push(`${hours} ${hours === 1 ? "hour" : "hours"}`);
  if (minutes) parts.push(`${minutes} min`);
  if (rest && !days && !hours) parts.push(`${rest} s`);
  return parts.length ? parts.join(" ") : "0 s";
}

export function formatThreshold(unit: string, value: number): string {
  switch (unit) {
    case "seconds":
      return formatDuration(value);
    case "GBP":
      return money.format(value);
    default:
      return `${number.format(value)} ${unit === "count" ? "" : unit}`.trim();
  }
}

/** Turns a code such as network_device into "Network device". */
export function humanise(code: string): string {
  const text = code.replace(/_/g, " ");
  return text.charAt(0).toUpperCase() + text.slice(1);
}
