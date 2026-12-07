import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { z } from "zod";
import { ApiError, NetworkError, onSessionChange, refreshSession, request, setSession } from "../api/http";

const session = (token: string) => ({ user: { id: "u1", phone: "+6281200000000", email: "", displayName: "Budi Santoso" }, accessToken: token });
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

let calls: { url: string; init: RequestInit }[] = [];

function mockFetch(handler: (url: string, init: RequestInit) => Response | Promise<Response>) {
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return handler(url, init);
  }));
}

const header = (init: RequestInit, name: string) => (init.headers as Record<string, string>)[name];

beforeEach(() => {
  calls = [];
  setSession(null);
});
afterEach(() => vi.unstubAllGlobals());

describe("request", () => {
  it("sends the web client header, same-origin credentials and the bearer token", async () => {
    setSession(session("tok-1"));
    mockFetch(() => json(200, { ok: true }));
    await request("GET", "/auth/me", { schema: z.object({ ok: z.boolean() }) });
    expect(calls[0]!.url).toBe("/api/auth/me");
    expect(header(calls[0]!.init, "X-Catetin-Client")).toBe("web");
    expect(header(calls[0]!.init, "Authorization")).toBe("Bearer tok-1");
    expect(calls[0]!.init.credentials).toBe("same-origin");
  });

  it("refreshes once on 401 and retries with the new token", async () => {
    setSession(session("old"));
    mockFetch((url, init) => {
      if (url === "/api/auth/refresh") return json(200, session("new"));
      return header(init, "Authorization") === "Bearer new" ? json(200, { ok: true }) : json(401, { error: "expired" });
    });
    await request("GET", "/workspaces", { schema: z.object({ ok: z.boolean() }) });
    expect(calls.map((c) => c.url)).toEqual(["/api/workspaces", "/api/auth/refresh", "/api/workspaces"]);
  });

  it("shares one refresh between concurrent 401s", async () => {
    setSession(session("old"));
    mockFetch(async (url, init) => {
      if (url === "/api/auth/refresh") {
        await new Promise((r) => setTimeout(r, 10));
        return json(200, session("new"));
      }
      return header(init, "Authorization") === "Bearer new" ? json(200, {}) : json(401, {});
    });
    await Promise.all([request("GET", "/a"), request("GET", "/b"), request("GET", "/c")]);
    expect(calls.filter((c) => c.url === "/api/auth/refresh")).toHaveLength(1);
  });

  it("ends the session when the refresh cookie is rejected", async () => {
    setSession(session("old"));
    const seen: unknown[] = [];
    const off = onSessionChange((s) => seen.push(s));
    mockFetch((url) => (url === "/api/auth/refresh" ? json(401, { error: "not signed in" }) : json(401, {})));
    await expect(request("GET", "/workspaces")).rejects.toMatchObject({ status: 401 });
    expect(seen).toEqual([null]);
    off();
  });

  it("maps errors to ApiError with the server message, and transport failures to NetworkError", async () => {
    mockFetch(() => json(409, { error: "this passkey is already registered" }));
    await expect(request("POST", "/x", { auth: false })).rejects.toEqual(new ApiError(409, "this passkey is already registered"));

    vi.stubGlobal("fetch", vi.fn(async () => {
      throw new TypeError("Failed to fetch");
    }));
    await expect(request("GET", "/x", { auth: false })).rejects.toBeInstanceOf(NetworkError);
  });

  it("rejects a response that does not match the schema", async () => {
    mockFetch(() => json(200, { id: 5 }));
    await expect(request("GET", "/x", { auth: false, schema: z.object({ id: z.string() }) })).rejects.toThrow();
  });
});

describe("refreshSession", () => {
  it("returns null without a session cookie", async () => {
    mockFetch(() => json(401, { error: "not signed in" }));
    expect(await refreshSession()).toBeNull();
  });
});
