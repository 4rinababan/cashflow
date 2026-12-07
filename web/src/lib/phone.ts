import { ValidationError } from "./errors";

// Mirror of the backend rule (internal/users NormalizePhone): Indonesian
// local forms become E.164; anything else must already be E.164. The server
// re-validates; this only gives an early, local error.
export const INVALID_PHONE = "Nomor HP tidak valid. Contoh: 0812 3456 7890.";

export function normalizePhone(raw: string): string {
  let s = raw.replace(/[\s\-.()]/g, "");
  if (s.startsWith("08")) s = "+62" + s.slice(1);
  else if (s.startsWith("628")) s = "+" + s;
  else if (!s.startsWith("+")) throw new ValidationError(INVALID_PHONE);
  if (!/^\+[1-9]\d{7,14}$/.test(s)) throw new ValidationError(INVALID_PHONE);
  return s;
}
