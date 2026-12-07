import { ApiError } from "../../api/http";
import type { Category, ReceiptDraft } from "../../api/schemas";
import { userMessage } from "../../lib/errors";
import type { TransactionPrefill } from "./TransactionForm";

/** Scan errors in words that say what to do next; the rest as usual. */
export function scanErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 429) return "Batas scan struk hari ini sudah habis. Coba lagi besok, atau isi transaksi secara manual.";
    if (err.status === 503) return "Scan struk belum aktif di server. Isi transaksi secara manual dulu.";
    if (err.status === 422) return "Struk tidak terbaca. Foto lebih dekat di tempat terang, atau isi secara manual.";
    if (err.status === 400) return "Foto tidak bisa dipakai. Pakai JPEG, PNG, atau WebP di bawah 8 MB.";
  }
  return userMessage(err);
}

/** The form's starting values from a scan; the category is matched by name when the AI guessed one we have. */
export function prefillFromDraft(draft: ReceiptDraft, categories: Category[]): TransactionPrefill {
  const guess = draft.categoryGuess.trim().toLowerCase();
  const category = guess ? categories.find((c) => c.kind === "expense" && !c.archived && c.name.toLowerCase() === guess) : undefined;
  return {
    direction: "expense",
    amountMinor: draft.totalMinor > 0 ? draft.totalMinor : undefined,
    occurredAt: draft.occurredAt ?? undefined,
    note: draft.merchant.trim().slice(0, 500),
    categoryId: category?.id,
    receiptPhotoId: draft.receiptPhotoId,
  };
}
