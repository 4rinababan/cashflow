import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { authApi } from "../../api/auth";
import { passkeysApi } from "../../api/passkeys";
import { Button, Card, ErrorBox, Loading, PageTitle } from "../../components/ui";
import { formatDay } from "../../lib/dates";
import { passkeysSupported } from "../../lib/webauthn";
import { useSession } from "../../session/session";
import { deviceName } from "./device";
import { ChangePassword } from "./ChangePassword";
import { PushSettings } from "./PushSettings";

export default function Profile() {
  const { user } = useSession();
  const navigate = useNavigate();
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
  const logout = useMutation({ mutationFn: authApi.logout, onSettled: () => navigate("/masuk", { replace: true }) });
  const deleteAccount = useMutation({ mutationFn: authApi.deleteAccount, onSuccess: () => navigate("/", { replace: true }) });

  return (
    <>
      <PageTitle title="Profil" />
      <Card>
        <div className="flex items-center gap-4">
          <span className="flex h-14 w-14 items-center justify-center rounded-full bg-brand/10 text-xl font-bold text-brand">
            {user?.displayName.slice(0, 1).toUpperCase()}
          </span>
          <div className="min-w-0">
            <p className="truncate text-lg font-semibold text-navy">{user?.displayName}</p>
            <p className="truncate text-sm text-slate-500">
              {user?.phone}
              {user?.email ? ` · ${user.email}` : ""}
            </p>
          </div>
        </div>
      </Card>

      <Card className="mt-6">
        <div className="mb-2 flex items-center justify-between gap-2">
          <div>
            <h2 className="font-semibold text-navy">Passkey</h2>
            <p className="text-sm text-slate-500">Masuk dengan sidik jari, wajah, atau PIN perangkat, tanpa kata sandi.</p>
          </div>
          {passkeysSupported() && (
            <Button variant="secondary" busy={add.isPending} onClick={() => add.mutate()}>
              + Passkey
            </Button>
          )}
        </div>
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
      </Card>

      <ChangePassword />

      <PushSettings />

      <div className="mt-6 space-y-3">
        <ErrorBox error={logout.error ?? deleteAccount.error} />
        <Button variant="secondary" className="w-full" busy={logout.isPending} onClick={() => logout.mutate()}>
          Keluar
        </Button>
        <Button
          variant="danger"
          className="w-full"
          busy={deleteAccount.isPending}
          onClick={() => {
            const typed = window.prompt(
              "Akun Anda dan semua workspace yang hanya Anda miliki akan dihapus permanen. Ketik HAPUS untuk melanjutkan.",
            );
            if (typed?.trim() === "HAPUS") deleteAccount.mutate();
          }}
        >
          Hapus akun
        </Button>
      </div>
    </>
  );
}
