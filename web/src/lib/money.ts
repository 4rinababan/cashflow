// Amounts are integers in minor units (cents), exactly as the backend stores
// them — IDR included (Rp 35.000 is 3500000). Never a float on the wire.

const idr = new Intl.NumberFormat("id-ID", { maximumFractionDigits: 0 });

export function formatMoney(minor: number, currency = "IDR"): string {
  const abs = Math.abs(minor);
  const sign = minor < 0 ? "-" : ""; // -0 and 0 both print without a sign
  const whole = Math.trunc(abs / 100);
  if (currency.toUpperCase() === "IDR") return `${sign}Rp${idr.format(whole)}`;
  const cents = String(abs % 100).padStart(2, "0");
  return `${sign}${currency.toUpperCase()} ${idr.format(whole)},${cents}`;
}

/**
 * Parses what a user typed: a whole amount ("35000", "35.000") or one with
 * exactly two decimals ("12,50"). Null for empty, zero, negative or invalid.
 */
export function parseAmountToMinor(input: string): number | null {
  const s = input.trim();
  if (s.length === 0 || s.length > 20) return null;
  let minor: number;
  const decimal = /^(\d{1,3}(?:[.,]\d{3})+|\d+)[.,](\d{2})$/.exec(s);
  if (decimal) {
    minor = Number(decimal[1]!.replace(/[.,]/g, "")) * 100 + Number(decimal[2]);
  } else if (/^(\d{1,3}(?:[.,]\d{3})+|\d+)$/.test(s)) {
    minor = Number(s.replace(/[.,]/g, "")) * 100;
  } else {
    return null;
  }
  if (!Number.isSafeInteger(minor) || minor <= 0) return null;
  return minor;
}

/** Minor units back to what an input field shows ("35000" or "12,50"). */
export function minorToInput(minor: number): string {
  const whole = Math.trunc(minor / 100);
  const cents = minor % 100;
  return cents === 0 ? String(whole) : `${whole},${String(cents).padStart(2, "0")}`;
}
