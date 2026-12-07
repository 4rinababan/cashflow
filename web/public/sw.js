// Catetin service worker: shows Web Push notifications only. It does not
// cache pages, so a deploy never leaves a stale app behind.
"use strict";

const INBOX = "/app/notifikasi";

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

function text(value, max) {
  return typeof value === "string" ? value.slice(0, max) : "";
}

self.addEventListener("push", (event) => {
  let data = {};
  try {
    data = event.data ? event.data.json() : {};
  } catch {
    data = {};
  }
  const title = text(data.title, 80) || "Catetin";
  const options = {
    body: text(data.body, 200),
    icon: "/catetin-mark.svg",
    badge: "/catetin-mark.svg",
    tag: text(data.id, 64) || undefined,
    data: { url: INBOX },
  };
  const image = text(data.image, 200);
  if (/^\/broadcast-images\/[0-9a-f-]{36}$/.test(image)) options.image = "/api" + image;
  event.waitUntil(self.registration.showNotification(title, options));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      for (const client of windows) {
        if (new URL(client.url).origin === self.location.origin && "focus" in client) {
          await client.focus();
          if ("navigate" in client) await client.navigate(INBOX);
          return;
        }
      }
      await self.clients.openWindow(INBOX);
    })(),
  );
});
