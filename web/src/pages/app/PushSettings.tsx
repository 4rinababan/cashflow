import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card, ErrorBox } from "../../components/ui";
import { currentSubscription, disablePush, enablePush, pushSupported } from "../../lib/push";

/** Profile card: turn browser push notifications on or off for this device. */
export function PushSettings() {
  const queryClient = useQueryClient();
  const supported = pushSupported();
  const state = useQuery({
    queryKey: ["push", "subscribed"],
    queryFn: async () => (await currentSubscription()) !== null,
    enabled: supported,
  });
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["push"] });
  const enable = useMutation({ mutationFn: enablePush, onSettled: refresh });
  const disable = useMutation({ mutationFn: disablePush, onSettled: refresh });

  const blocked = supported && (Notification.permission === "denied" || enable.data === "denied");
  const on = state.data === true;

  return (
    <Card className="mt-6">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h2 className="font-semibold text-navy">Notifikasi di perangkat ini</h2>
          <p className="text-sm text-slate-500">
            {!supported
              ? "Browser ini belum mendukung notifikasi push. Kabar terbaru tetap ada di menu Notifikasi."
              : blocked
                ? "Notifikasi diblokir. Izinkan dari pengaturan situs di browser, lalu coba lagi."
                : on
                  ? "Aktif: kabar fitur baru dan promo muncul walau Catetin tidak dibuka."
                  : "Dapatkan kabar fitur baru dan promo walau Catetin tidak dibuka."}
          </p>
        </div>
        {supported && !state.isLoading && (
          <Button
            variant={on ? "secondary" : "primary"}
            busy={enable.isPending || disable.isPending}
            disabled={blocked && !on}
            onClick={() => (on ? disable.mutate() : enable.mutate())}
          >
            {on ? "Matikan" : "Aktifkan"}
          </Button>
        )}
      </div>
      <ErrorBox error={enable.error ?? disable.error ?? state.error} />
    </Card>
  );
}
