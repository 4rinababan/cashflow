import type { z } from "zod";
import { authResultSchema, type AuthResult } from "./schemas";

/** A non-2xx answer from the API; message is the server's own text when it sent one. */
export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

/** The request never got an answer (offline, DNS, proxy down). */
export class NetworkError extends Error {
  constructor() {
    super("Tidak ada koneksi ke server.");
    this.name = "NetworkError";
  }
}

const BASE = "/api";
// Asks the API for cookie mode: the refresh token lives only in an HttpOnly
// cookie this code cannot read (backend internal/auth/webcookie.go).
const CLIENT_HEADER = { "X-Catetin-Client": "web" } as const;

// The access token is kept in memory only; a reload gets a new one from the
// refresh cookie.
let accessToken: string | null = null;
let refreshing: Promise<AuthResult | null> | null = null;
const sessionListeners = new Set<(result: AuthResult | null) => void>();

/** Called with the new session after a refresh, or null when it is gone. */
export function onSessionChange(listener: (result: AuthResult | null) => void): () => void {
  sessionListeners.add(listener);
  return () => sessionListeners.delete(listener);
}

export function setSession(result: AuthResult | null): void {
  accessToken = result?.accessToken ?? null;
  for (const listener of sessionListeners) listener(result);
}

export function hasAccessToken(): boolean {
  return accessToken !== null;
}

async function send(method: string, path: string, body: unknown, withAuth: boolean, signal?: AbortSignal): Promise<Response> {
  const headers: Record<string, string> = { ...CLIENT_HEADER };
  // FormData (a file upload) sets its own multipart Content-Type and boundary.
  const isForm = body instanceof FormData;
  if (body !== undefined && !isForm) headers["Content-Type"] = "application/json";
  if (withAuth && accessToken) headers.Authorization = `Bearer ${accessToken}`;
  try {
    return await fetch(BASE + path, {
      method,
      headers,
      body: body === undefined ? undefined : isForm ? body : JSON.stringify(body),
      credentials: "same-origin",
      signal,
    });
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") throw err;
    throw new NetworkError();
  }
}

async function errorFrom(response: Response): Promise<ApiError> {
  let message = "";
  try {
    const data: unknown = await response.json();
    if (data && typeof data === "object" && "error" in data && typeof data.error === "string") message = data.error;
  } catch {
    // Non-JSON error page (proxy): status alone.
  }
  return new ApiError(response.status, message);
}

/**
 * Trades the refresh cookie for a new session. Concurrent callers share one
 * request, so a burst of 401s rotates the cookie once. Null: no session.
 */
export function refreshSession(): Promise<AuthResult | null> {
  refreshing ??= (async () => {
    try {
      const response = await send("POST", "/auth/refresh", {}, false);
      if (response.status === 401 || response.status === 400) {
        setSession(null);
        return null;
      }
      if (!response.ok) throw await errorFrom(response);
      const result = authResultSchema.parse(await response.json());
      setSession(result);
      return result;
    } finally {
      refreshing = null;
    }
  })();
  return refreshing;
}

export interface RequestOptions<T> {
  /** JSON-encoded, except FormData, which is sent as multipart/form-data. */
  body?: unknown;
  schema?: z.ZodType<T>;
  /** Default true: send the access token and refresh once on 401. */
  auth?: boolean;
  signal?: AbortSignal;
}

/**
 * One API call. Parses the JSON answer with schema (a response that does not
 * match is a bug and throws), refreshes once on an expired access token, and
 * turns every failure into ApiError or NetworkError.
 */
export async function request<T = void>(method: string, path: string, options: RequestOptions<T> = {}): Promise<T> {
  const withAuth = options.auth ?? true;
  let response = await send(method, path, options.body, withAuth, options.signal);
  if (response.status === 401 && withAuth) {
    if (await refreshSession()) {
      response = await send(method, path, options.body, withAuth, options.signal);
    }
  }
  if (!response.ok) throw await errorFrom(response);
  if (!options.schema) return undefined as T;
  // 204: "nothing" is a valid answer only for a schema that allows undefined.
  if (response.status === 204) return options.schema.parse(undefined);
  return options.schema.parse(await response.json());
}

/** Like request, but also returns the HTTP status (202 vs 200 matters for signup). */
export async function requestWithStatus<T>(method: string, path: string, schema: z.ZodType<T>, body?: unknown): Promise<{ status: number; data: T | null }> {
  const response = await send(method, path, body, false);
  if (!response.ok) throw await errorFrom(response);
  if (response.status === 202) return { status: 202, data: null };
  return { status: response.status, data: schema.parse(await response.json()) };
}

/** Escapes one path segment taken from data. */
export const seg = (value: string): string => encodeURIComponent(value);
