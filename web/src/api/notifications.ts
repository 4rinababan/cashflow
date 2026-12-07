import { z } from "zod";
import { request, seg } from "./http";
import { notificationSchema, type Notification } from "./schemas";

const listSchema = z.object({ notifications: z.array(notificationSchema), unread: z.number().int().nonnegative() });
export type NotificationList = z.infer<typeof listSchema>;

/** Browser PushSubscription.toJSON(), the only part the server keeps. */
export interface PushSubscriptionBody {
  endpoint: string;
  keys: { p256dh: string; auth: string };
}

export const notificationsApi = {
  list: (): Promise<NotificationList> => request("GET", "/notifications", { schema: listSchema }),
  /** The newest unread one to show as a popup, or null (204). */
  popup: async (): Promise<Notification | null> =>
    (await request("GET", "/notifications/popup", { schema: notificationSchema.optional() })) ?? null,
  markRead: (id: string): Promise<void> => request("POST", `/notifications/${seg(id)}/read`),
  markAllRead: (): Promise<void> => request("POST", "/notifications/read-all"),

  pushKey: async (): Promise<string> =>
    (await request("GET", "/push/web/key", { schema: z.object({ publicKey: z.string() }), auth: false })).publicKey,
  subscribe: (sub: PushSubscriptionBody): Promise<void> => request("POST", "/push/web/subscriptions", { body: sub }),
  unsubscribe: (endpoint: string): Promise<void> => request("DELETE", "/push/web/subscriptions", { body: { endpoint } }),
};

/** Image paths come from the API ("/broadcast-images/…"); the web app reaches the API under /api. */
export function imageSrc(path: string | null): string | null {
  return path && path.startsWith("/broadcast-images/") ? `/api${path}` : null;
}

/**
 * Where a call-to-action goes. In-app paths stay in the SPA; https links
 * open in a new tab. Anything else (the server already rejects it) is dropped.
 */
export function ctaTarget(url: string | null): { kind: "app"; to: string } | { kind: "external"; href: string } | null {
  if (!url) return null;
  if (/^\/app(\/[a-z0-9-]+)*\/?$/.test(url)) return { kind: "app", to: url };
  try {
    const u = new URL(url);
    if (u.protocol === "https:" && !u.username && !u.password) return { kind: "external", href: u.href };
  } catch {
    // not a URL
  }
  return null;
}
