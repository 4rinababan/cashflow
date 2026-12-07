import { ZodError } from "zod";
import { ApiError, NetworkError } from "../api/http";
import { PasskeyError } from "./webauthn";

/** Short Indonesian message safe to show the user. */
export function userMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 429) return "Terlalu banyak percobaan, coba lagi nanti.";
    if (err.status === 401) return "Sesi berakhir, silakan masuk lagi.";
    if (err.status === 410) return "Waktu verifikasi habis. Silakan mulai lagi.";
    if (err.status >= 500) return "Server sedang bermasalah, coba lagi nanti.";
    return err.message || "Permintaan ditolak server.";
  }
  if (err instanceof NetworkError || err instanceof PasskeyError) return err.message;
  if (err instanceof ZodError) {
    console.error("Unexpected API response shape", err);
    return "Respons server tidak dikenali. Muat ulang halaman.";
  }
  if (err instanceof Error && err.name === "ValidationError") return err.message;
  console.error(err);
  return "Terjadi kesalahan tak terduga.";
}

/** An input problem found before calling the server; its message is for the user. */
export class ValidationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ValidationError";
  }
}
