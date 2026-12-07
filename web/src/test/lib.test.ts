import { describe, expect, it } from "vitest";
import { formatMoney, minorToInput, parseAmountToMinor } from "../lib/money";
import { normalizePhone } from "../lib/phone";
import { fromBase64Url, toBase64Url } from "../lib/webauthn";
import { isoDate, monthRange } from "../lib/dates";

describe("money", () => {
  it.each([
    ["35000", 3_500_000],
    ["35.000", 3_500_000],
    ["1.250.000", 125_000_000],
    ["12,50", 1_250],
    ["1.500,25", 150_025],
    [" 7 ", 700],
  ])("parses %s", (input, minor) => expect(parseAmountToMinor(input)).toBe(minor));

  it.each(["", "0", "-5", "abc", "12,5", "1.2.3", "99999999999999999999"])("rejects %j", (input) =>
    expect(parseAmountToMinor(input)).toBeNull(),
  );

  it("formats IDR without decimals and never prints -0", () => {
    expect(formatMoney(3_500_000)).toBe("Rp35.000");
    expect(formatMoney(-125_000_000)).toBe("-Rp1.250.000");
    expect(formatMoney(-0)).toBe("Rp0");
  });

  it("round-trips through the input format", () => {
    for (const minor of [3_500_000, 1_250, 100]) expect(parseAmountToMinor(minorToInput(minor))).toBe(minor);
  });
});

describe("phone", () => {
  it.each([
    ["081200000000", "+6281200000000"],
    ["0812-0000-0000", "+6281200000000"],
    ["6281200000000", "+6281200000000"],
    ["(+62) 812.0000.0000", "+6281200000000"],
    ["+14155550100", "+14155550100"],
  ])("normalizes %s", (raw, e164) => expect(normalizePhone(raw)).toBe(e164));

  it.each(["", "812000000", "+0812000000", "+62812", "budi@example.com"])("rejects %j", (raw) =>
    expect(() => normalizePhone(raw)).toThrow("Nomor HP tidak valid"),
  );
});

describe("base64url", () => {
  it("round-trips arbitrary bytes without padding", () => {
    const bytes = new Uint8Array([0, 251, 255, 62, 63, 1, 2]);
    const encoded = toBase64Url(bytes.buffer);
    expect(encoded).not.toMatch(/[+/=]/);
    expect(new Uint8Array(fromBase64Url(encoded))).toEqual(bytes);
  });
});

describe("dates", () => {
  it("uses the local calendar day, not UTC", () => {
    expect(isoDate(new Date(2026, 11, 7, 23, 59))).toBe("2026-12-07");
  });
  it("spans a whole month", () => {
    expect(monthRange(new Date(2026, 1, 10))).toEqual({ from: "2026-02-01", to: "2026-02-28" });
  });
});
