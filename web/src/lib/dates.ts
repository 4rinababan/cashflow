const pad = (n: number) => String(n).padStart(2, "0");

/** Local calendar date as YYYY-MM-DD (never via toISOString, which shifts to UTC). */
export function isoDate(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

export function monthRange(d = new Date()): { from: string; to: string } {
  return {
    from: isoDate(new Date(d.getFullYear(), d.getMonth(), 1)),
    to: isoDate(new Date(d.getFullYear(), d.getMonth() + 1, 0)),
  };
}

const dayFormat = new Intl.DateTimeFormat("id-ID", { day: "numeric", month: "short", year: "numeric" });
const monthFormat = new Intl.DateTimeFormat("id-ID", { month: "short", year: "numeric" });

export function formatDay(isoDay: string): string {
  const [y, m, d] = isoDay.slice(0, 10).split("-").map(Number);
  return dayFormat.format(new Date(y!, m! - 1, d!));
}

/** "2026-12" -> "Des 2026". */
export function formatMonth(yearMonth: string): string {
  const [y, m] = yearMonth.split("-").map(Number);
  return monthFormat.format(new Date(y!, m! - 1, 1));
}

const longMonthFormat = new Intl.DateTimeFormat("id-ID", { month: "long", year: "numeric" });

/** First day of the month n months after d's month (n may be negative). */
export function shiftMonth(d: Date, n: number): Date {
  return new Date(d.getFullYear(), d.getMonth() + n, 1);
}

/** "Desember 2026". */
export function formatMonthLong(d: Date): string {
  return longMonthFormat.format(d);
}
