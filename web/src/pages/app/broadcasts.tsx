import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { ctaTarget, imageSrc, notificationsApi } from "../../api/notifications";
import type { Notification } from "../../api/schemas";
import { Button, Modal } from "../../components/ui";
import { useSession } from "../../session/session";

// Broadcasts from the Catetin team: the bell in the header, the popup for
// the newest unread one, and the shared pieces the inbox page uses.

export function useNotifications() {
  const { user } = useSession();
  return useQuery({
    queryKey: ["notifications", user?.id, "list"],
    queryFn: notificationsApi.list,
    refetchInterval: 5 * 60_000,
  });
}

// The popup is not refetched: one popup per app load, never a chain of them.
const refreshLists = (queryClient: QueryClient) =>
  queryClient.invalidateQueries({ queryKey: ["notifications"], predicate: (q) => q.queryKey[2] !== "popup" });

export function useMarkRead() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: notificationsApi.markRead,
    onSuccess: () => refreshLists(queryClient),
  });
}

export function useMarkAllRead() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: notificationsApi.markAllRead,
    onSuccess: () => refreshLists(queryClient),
  });
}

export function NotificationBell() {
  const list = useNotifications();
  const unread = list.data?.unread ?? 0;
  const label = unread > 0 ? `Notifikasi, ${unread} belum dibaca` : "Notifikasi";
  return (
    <Link to="/app/notifikasi" aria-label={label} className="relative rounded-full p-2 text-slate-600 hover:bg-slate-100">
      <svg aria-hidden="true" viewBox="0 0 24 24" className="h-5 w-5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9" />
        <path d="M10.3 21a1.94 1.94 0 0 0 3.4 0" />
      </svg>
      {unread > 0 && (
        <span className="absolute -right-0.5 -top-0.5 min-w-[1.1rem] rounded-full bg-expense px-1 text-center text-[10px] font-bold leading-[1.1rem] text-white">
          {unread > 9 ? "9+" : unread}
        </span>
      )}
    </Link>
  );
}

/** The call-to-action of a broadcast: in-app paths stay in the SPA, https links open a new tab. */
export function CtaButton({ n, onGo }: { n: Notification; onGo?: () => void }) {
  const navigate = useNavigate();
  const target = ctaTarget(n.ctaUrl);
  if (!n.ctaLabel || !target) return null;
  if (target.kind === "app") {
    return (
      <Button
        onClick={() => {
          onGo?.();
          navigate(target.to);
        }}
      >
        {n.ctaLabel}
      </Button>
    );
  }
  return (
    <a
      href={target.href}
      target="_blank"
      rel="noopener noreferrer"
      onClick={onGo}
      className="inline-flex items-center justify-center rounded-xl bg-brand px-4 py-2.5 text-sm font-semibold text-white hover:bg-brand-dark"
    >
      {n.ctaLabel} ↗
    </a>
  );
}

export function NotificationImage({ n, className = "" }: { n: Notification; className?: string }) {
  const src = imageSrc(n.imageUrl);
  if (!src) return null;
  return <img src={src} alt="" loading="lazy" className={`w-full rounded-xl bg-slate-100 object-cover ${className}`} />;
}

/**
 * Shows the newest unread broadcast once per app load. Closing it, or
 * following its link, marks it read. A failed fetch shows nothing: the
 * popup is optional and the inbox shows the same content with its own error.
 */
export function BroadcastPopup() {
  const { user } = useSession();
  const popup = useQuery({
    queryKey: ["notifications", user?.id, "popup"],
    queryFn: notificationsApi.popup,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const markRead = useMarkRead();
  const [closedId, setClosedId] = useState<string | null>(null);
  const n = popup.data;
  const open = !!n && closedId !== n.id;

  const close = () => {
    if (!n || closedId === n.id) return;
    setClosedId(n.id);
    markRead.mutate(n.id);
  };

  return (
    <Modal open={open} title={n?.title ?? ""} onClose={close}>
      {n && (
        <div className="space-y-4">
          <NotificationImage n={n} className="max-h-72" />
          <p className="whitespace-pre-line text-sm leading-relaxed text-slate-600">{n.body}</p>
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="ghost" onClick={close}>
              Tutup
            </Button>
            <CtaButton n={n} onGo={close} />
          </div>
        </div>
      )}
    </Modal>
  );
}
