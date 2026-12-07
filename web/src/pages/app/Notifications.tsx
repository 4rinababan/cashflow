import { Button, Card, Empty, ErrorBox, Loading, PageTitle } from "../../components/ui";
import { formatDay } from "../../lib/dates";
import { CtaButton, NotificationImage, useMarkAllRead, useMarkRead, useNotifications } from "./broadcasts";

export default function Notifications() {
  const list = useNotifications();
  const markRead = useMarkRead();
  const markAll = useMarkAllRead();
  const items = list.data?.notifications ?? [];
  const unread = list.data?.unread ?? 0;

  return (
    <>
      <PageTitle
        title="Notifikasi"
        action={
          unread > 0 && (
            <Button variant="secondary" busy={markAll.isPending} onClick={() => markAll.mutate()}>
              Tandai semua dibaca
            </Button>
          )
        }
      />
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
