import { ValidationError } from "./errors";

/** The server's cap (backend internal/receipts maxImageBytes). */
export const MAX_RECEIPT_BYTES = 8 * 1024 * 1024;
const SERVER_TYPES = new Set(["image/jpeg", "image/png", "image/webp"]);
// Enough for the AI to read small print, and a phone photo drops from
// several MB to a few hundred KB, which matters on mobile data.
const MAX_EDGE = 2000;

/**
 * Turns a picked photo into what POST /receipts/scan accepts: re-encoded as
 * JPEG with the long edge at most 2000 px. When this browser cannot decode
 * the file (e.g. HEIC outside Safari) the original is sent instead, but only
 * if it is already a type and size the server takes; otherwise the user
 * gets a ValidationError explaining what to pick.
 */
export async function prepareReceiptImage(file: Blob): Promise<Blob> {
  if (!file.type.startsWith("image/")) throw new ValidationError("Pilih file gambar (foto struk).");
  const resized = await resizeToJpeg(file);
  const out = resized ?? file;
  if (!SERVER_TYPES.has(out.type)) throw new ValidationError("Format foto tidak didukung. Pakai JPEG, PNG, atau WebP.");
  if (out.size > MAX_RECEIPT_BYTES) throw new ValidationError("Foto terlalu besar (maksimal 8 MB).");
  return out;
}

/** Null when the browser cannot decode or re-encode the image. */
async function resizeToJpeg(file: Blob): Promise<Blob | null> {
  if (typeof createImageBitmap !== "function" || typeof document === "undefined") return null;
  let bitmap: ImageBitmap;
  try {
    bitmap = await createImageBitmap(file); // applies EXIF rotation
  } catch {
    return null; // undecodable here: the caller decides whether the original is acceptable
  }
  try {
    const scale = Math.min(1, MAX_EDGE / Math.max(bitmap.width, bitmap.height));
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, Math.round(bitmap.width * scale));
    canvas.height = Math.max(1, Math.round(bitmap.height * scale));
    const ctx = canvas.getContext("2d");
    if (!ctx) return null;
    ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
    return await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/jpeg", 0.85));
  } finally {
    bitmap.close();
  }
}
