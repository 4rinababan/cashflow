import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setSession } from "../api/http";
import { ledgerApi } from "../api/ledger";
import { receiptsApi } from "../api/receipts";
import type { Category, ReceiptDraft } from "../api/schemas";
import { formatMonthLong, monthRange, shiftMonth } from "../lib/dates";
import { MAX_RECEIPT_BYTES, prepareReceiptImage } from "../lib/image";
import { prefillFromDraft, scanErrorMessage } from "../pages/app/receiptDraft";

const draft: ReceiptDraft = {
  merchant: "Toko Maju",
  occurredAt: "2026-12-01",
  currency: "IDR",
  totalMinor: 3_500_000,
  categoryGuess: "food",
  lineItems: [{ description: "Kopi", amountMinor: 3_500_000 }],
  confidence: 0.9,
  receiptPhotoId: "11111111-1111-1111-1111-111111111111",
};

const category = (id: string, name: string, kind: "income" | "expense", archived = false): Category => ({
  id,
  name,
  kind,
  archived,
  createdAt: "2026-01-01T00:00:00Z",
});

let calls: { url: string; init: RequestInit }[] = [];
beforeEach(() => {
  calls = [];
  setSession({ user: { id: "u1", phone: "+6281200000000", email: "", displayName: "Budi Santoso" }, accessToken: "tok" });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      const body = url.startsWith("/api/receipts") ? draft : { items: [], total: 0, limit: 50, offset: 0 };
      return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    }),
  );
});
afterEach(() => vi.unstubAllGlobals());

describe("receiptsApi.scan", () => {
  it("posts the photo as multipart with the workspace and parses the draft", async () => {
    const got = await receiptsApi.scan("ws-1", new Blob(["x"], { type: "image/jpeg" }));
    expect(got).toEqual(draft);
    const { url, init } = calls[0]!;
    expect(url).toBe("/api/receipts/scan");
    expect(init.method).toBe("POST");
    // The browser must set the multipart boundary itself.
    expect((init.headers as Record<string, string>)["Content-Type"]).toBeUndefined();
    const form = init.body as FormData;
    expect(form.get("workspaceId")).toBe("ws-1");
    expect((form.get("image") as File).type).toBe("image/jpeg");
  });
});

describe("ledgerApi.transactions", () => {
  it("sends the direction filter only when set", async () => {
    await ledgerApi.transactions("ws-1", { direction: "income", limit: 50, offset: 0 });
    await ledgerApi.transactions("ws-1", { limit: 50, offset: 0 });
    expect(new URL(calls[0]!.url, "http://x").searchParams.get("direction")).toBe("income");
    expect(new URL(calls[1]!.url, "http://x").searchParams.has("direction")).toBe(false);
  });
});

describe("prefillFromDraft", () => {
  const categories = [
    category("c-old", "Food", "expense", true),
    category("c-inc", "Food", "income"),
    category("c-food", "Food", "expense"),
  ];

  it("fills amount, date, note and photo, and matches an active expense category by name", () => {
    expect(prefillFromDraft(draft, categories)).toEqual({
      direction: "expense",
      amountMinor: 3_500_000,
      occurredAt: "2026-12-01",
      note: "Toko Maju",
      categoryId: "c-food",
      receiptPhotoId: draft.receiptPhotoId,
    });
  });

  it("leaves out what the AI could not read", () => {
    const p = prefillFromDraft({ ...draft, totalMinor: 0, occurredAt: null, categoryGuess: "", receiptPhotoId: undefined }, categories);
    expect(p.amountMinor).toBeUndefined();
    expect(p.occurredAt).toBeUndefined();
    expect(p.categoryId).toBeUndefined();
    expect(p.receiptPhotoId).toBeUndefined();
  });
});

describe("scanErrorMessage", () => {
  it.each([
    [429, "Batas scan"],
    [503, "belum aktif"],
    [422, "tidak terbaca"],
    [400, "JPEG, PNG, atau WebP"],
  ])("explains status %i", (status, text) => {
    expect(scanErrorMessage(new ApiError(status, "server text"))).toContain(text);
  });
});

describe("prepareReceiptImage (no decoder available)", () => {
  it("rejects files that are not images", async () => {
    await expect(prepareReceiptImage(new Blob(["x"], { type: "application/pdf" }))).rejects.toThrow("file gambar");
  });
  it("rejects image types the server does not take", async () => {
    await expect(prepareReceiptImage(new Blob(["x"], { type: "image/heic" }))).rejects.toThrow("tidak didukung");
  });
  it("rejects photos over the server cap", async () => {
    await expect(prepareReceiptImage(new Blob([new Uint8Array(MAX_RECEIPT_BYTES + 1)], { type: "image/jpeg" }))).rejects.toThrow("terlalu besar");
  });
  it("passes an acceptable photo through unchanged", async () => {
    const photo = new Blob(["x"], { type: "image/png" });
    await expect(prepareReceiptImage(photo)).resolves.toBe(photo);
  });
});

describe("month helpers", () => {
  it("shifts across year boundaries and formats in Indonesian", () => {
    const jan = new Date(2027, 0, 15);
    expect(shiftMonth(jan, -1)).toEqual(new Date(2026, 11, 1));
    expect(formatMonthLong(shiftMonth(jan, -1))).toBe("Desember 2026");
    expect(monthRange(new Date(2026, 1, 1))).toEqual({ from: "2026-02-01", to: "2026-02-28" });
  });
});
