import { afterEach, describe, expect, it, vi } from "vitest";
import { ctaTarget, imageSrc, notificationsApi } from "../api/notifications";
import { base64UrlToBytes } from "../lib/push";

const sample = {
  id: "0b6f8a52-8f8e-4f0c-9b1c-6c2f7f1f0a11",
  title: "Fitur baru",
  body: "Scan struk sekarang lebih cepat.",
  imageUrl: "/broadcast-images/0b6f8a52-8f8e-4f0c-9b1c-6c2f7f1f0a11",
  ctaLabel: null,
  ctaUrl: null,
  sentAt: "2026-12-07T05:00:00Z",
  read: false,
};

afterEach(() => vi.unstubAllGlobals());

describe("notificationsApi", () => {
  it("returns null for a 204 popup and the notification for a 200", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(null, { status: 204 })));
    expect(await notificationsApi.popup()).toBeNull();
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(sample), { status: 200 })));
    expect(await notificationsApi.popup()).toEqual(sample);
  });

  it("parses the list with its unread count", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ notifications: [sample], unread: 1 }), { status: 200 })));
    const list = await notificationsApi.list();
    expect(list.unread).toBe(1);
    expect(list.notifications[0]!.title).toBe("Fitur baru");
  });
});

describe("imageSrc", () => {
  it("prefixes API image paths and drops anything else", () => {
    expect(imageSrc(sample.imageUrl)).toBe(`/api${sample.imageUrl}`);
    expect(imageSrc(null)).toBeNull();
    expect(imageSrc("https://evil.example/x.png")).toBeNull();
    expect(imageSrc("//evil.example/x.png")).toBeNull();
  });
});

describe("ctaTarget", () => {
  it.each([
    ["/app/laporan", { kind: "app", to: "/app/laporan" }],
    ["/app", { kind: "app", to: "/app" }],
    ["https://catetin.online/promo", { kind: "external", href: "https://catetin.online/promo" }],
  ])("accepts %s", (url, want) => expect(ctaTarget(url)).toEqual(want));

  it.each([null, "", "javascript:alert(1)", "http://catetin.online", "//evil.example", "/admin", "https://a@evil.example", "/app/../admin"])(
    "rejects %j",
    (url) => expect(ctaTarget(url)).toBeNull(),
  );
});

describe("base64UrlToBytes", () => {
  it("decodes unpadded base64url", () => {
    expect(Array.from(base64UrlToBytes("-_8"))).toEqual([0xfb, 0xff]);
    expect(Array.from(base64UrlToBytes("AQID"))).toEqual([1, 2, 3]);
  });
});
