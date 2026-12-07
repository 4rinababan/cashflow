import { describe, expect, it } from "vitest";
import { ApiError } from "../api/http";
import { resetStartedSchema } from "../api/schemas";
import { userMessage } from "../lib/errors";
import { safeWaLink } from "../pages/WhatsAppVerify";

describe("password reset", () => {
  it("parses the start answer", () => {
    const started = resetStartedSchema.parse({ resetId: "r1", secret: "s", code: "123456", waLink: "https://wa.me/6281100000000?text=RESET+123456", expiresAt: "2026-12-07T10:10:00Z" });
    expect(started.code).toBe("123456");
  });

  it("opens only wa.me links", () => {
    expect(safeWaLink("https://wa.me/6281100000000?text=RESET+123456")).toBe("https://wa.me/6281100000000?text=RESET+123456");
    expect(safeWaLink("https://evil.example/wa.me")).toBeNull();
    expect(safeWaLink("javascript:alert(1)")).toBeNull();
  });

  it("explains an expired verification in Indonesian", () => {
    expect(userMessage(new ApiError(410, "password reset expired, start again"))).toBe("Waktu verifikasi habis. Silakan mulai lagi.");
  });
});
