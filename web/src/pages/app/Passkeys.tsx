import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { passkeysApi } from "../../api/passkeys";
import { Button, ErrorBox, Loading } from "../../components/ui";
import { formatDay } from "../../lib/dates";
import { passkeysSupported } from "../../lib/webauthn";
import { useSession } from "../../session/session";
import { deviceName } from "./device";

/** The user's passkeys: list, add one for this device, remove (opened from the profile menu). */
export function Passkeys() {
  const { user } = useSession();
  const queryClient = useQueryClient();
  const passkeys = useQuery({ queryKey: ["passkeys", user?.id], queryFn: passkeysApi.list });
  const add = useMutation({
    mutationFn: () => passkeysApi.add(deviceName()),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["passkeys"] }),
  });
  const remove = useMutation({
    mutationFn: passkeysApi.remove,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["passkeys"] }),
  });

  return (
    <>
      <p className="mb-4 text-sm text-slate-500">Masuk dengan sidik jari, wajah, atau PIN perangkat, tanpa kata sandi.</p>
      <ErrorBox error={add.error ?? remove.error} />
      {passkeys.isLoading ? (
        <Loading />
      ) : passkeys.error ? (
        <ErrorBox error={passkeys.error} onRetry={() => void passkeys.refetch()} />
      ) : (passkeys.data ?? []).length === 0 ? (
        <p className="py-3 text-sm text-slate-500">Belum ada passkey.</p>
      ) : (
        <ul className="divide-y divide-slate-100">
          {(passkeys.data ?? []).map((p) => (
            <li key={p.id} className="flex items-center gap-3 py-3">
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium text-slate-800">{p.name}</span>
                <span className="text-xs text-slate-500">
                  Dibuat {formatDay(p.createdAt)}
                  {p.lastUsedAt ? ` · terakhir dipakai ${formatDay(p.lastUsedAt)}` : ""}
                </span>
              </span>
              <Button
                variant="ghost"
                busy={remove.isPending && remove.variables === p.id}
                onClick={() => {
                  if (window.confirm(`Hapus passkey "${p.name}"?`)) remove.mutate(p.id);
                }}
              >
                Hapus
              </Button>
            </li>
          ))}
        </ul>
      )}
      {passkeysSupported() ? (
        <Button className="mt-4 w-full" busy={add.isPending} onClick={() => add.mutate()}>
          + Passkey untuk perangkat ini
        </Button>
      ) : (
        <p className="mt-4 text-sm text-slate-500">Browser ini belum mendukung passkey.</p>
      )}
    </>
  );
}
