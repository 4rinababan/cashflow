import { Button, Card, Empty, ErrorBox, Loading, PageHeader } from "../../components/ui";
import { formatDay } from "../../lib/dates";
import { CtaButton, NotificationImage, useMarkAllRead, useMarkRead, useNotifications } from "./broadcasts";
import { PushSettings } from "./PushSettings";

export default function Notifications() {
  const list = useNotifications();
  const markRead = useMarkRead();
  const markAll = useMarkAllRead();
  const items = list.data?.notifications ?? [];
  const unread = list.data?.unread ?? 0;

  return (
    <>
      <PageHeader
        title="Notifikasi"
        back="/app"
        trailing={
          unread > 0 && (
            <button
              type="button"
              disabled={markAll.isPending}
              onClick={() => markAll.mutate()}
              className="shrink-0 rounded-full bg-white/20 px-3 py-1.5 text-xs font-semibold text-white hover:bg-white/30 disabled:opacity-60 md:bg-brand/10 md:text-sm md:text-brand-dark md:hover:bg-brand/15"
            >
              Tandai semua dibaca
            </button>
          )
        }
      />
      <div className="mb-4">
        <PushSettings />
      </div>
      <ErrorBox error={markAll.error ?? markRead.error} />
      {list.isLoading ? (
        <Loading />
      ) : list.error ? (
        <ErrorBox error={list.error} onRetry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        <Empty title="Belum ada notifikasi">Kabar fitur baru dan promo dari tim Catetin akan muncul di sini.</Empty>
      ) : (
        <ul className="space-y-4">
          {items.map((n) => (
            <li key={n.id}>
              <Card className={n.read ? "" : "ring-2 ring-brand/30"}>
                <article className="space-y-3">
                  <header className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <h2 className="font-semibold text-navy">
                        {!n.read && <span className="mr-2 inline-block h-2 w-2 rounded-full bg-brand align-middle" aria-label="Belum dibaca" />}
                        {n.title}
                      </h2>
                      <p className="text-xs text-slate-500">{formatDay(n.sentAt)}</p>
                    </div>
                    {!n.read && (
                      <Button variant="ghost" busy={markRead.isPending && markRead.variables === n.id} onClick={() => markRead.mutate(n.id)}>
                        Tandai dibaca
                      </Button>
                    )}
                  </header>
                  <NotificationImage n={n} className="max-h-80" />
                  <p className="whitespace-pre-line text-sm leading-relaxed text-slate-600">{n.body}</p>
                  <CtaButton n={n} onGo={() => !n.read && markRead.mutate(n.id)} />
                </article>
              </Card>
            </li>
          ))}
        </ul>
      )}
    </>
  );
}
