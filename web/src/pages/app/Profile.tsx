import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { authApi } from "../../api/auth";
import { Button, ErrorBox, Icon, Modal, PageHeader, type IconName } from "../../components/ui";
import { useSession } from "../../session/session";
import { useWorkspace } from "../../session/workspace";
import { ChangePassword } from "./ChangePassword";
import { Passkeys } from "./Passkeys";

function MenuRow({ icon, title, caption, to, onClick }: { icon: IconName; title: string; caption?: string; to?: string; onClick?: () => void }) {
  const body = (
    <>
      <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-brand/10 text-brand">
        <Icon name={icon} className="text-xl" />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate font-semibold text-slate-800">{title}</span>
        {caption && <span className="block truncate text-xs text-slate-500">{caption}</span>}
      </span>
      <Icon name="chevronRight" className="text-2xl text-slate-400" />
    </>
  );
  const cls = "flex w-full items-center gap-3 px-4 py-3.5 text-left transition hover:bg-slate-50";
  return (
    <li>
      {to ? (
        <Link to={to} className={cls}>
          {body}
        </Link>
      ) : (
        <button type="button" onClick={onClick} className={cls}>
          {body}
        </button>
      )}
    </li>
  );
}

/** The "Akun" tab: who is signed in, then a menu like the Android profile screen. */
export default function Profile() {
  const { user } = useSession();
  const { current } = useWorkspace();
  const navigate = useNavigate();
  const [sheet, setSheet] = useState<"password" | "passkey" | null>(null);

  const logout = useMutation({ mutationFn: authApi.logout, onSettled: () => navigate("/masuk", { replace: true }) });
  const deleteAccount = useMutation({ mutationFn: authApi.deleteAccount, onSuccess: () => navigate("/", { replace: true }) });
  const contact = [user?.phone, user?.email].filter(Boolean).join(" · ");

  return (
    <>
      <PageHeader
        title={user?.displayName ?? ""}
        subtitle={contact}
        leading={
          <span className="flex h-14 w-14 shrink-0 items-center justify-center rounded-full bg-white text-2xl font-bold text-brand md:bg-brand/10">
            {user?.displayName.slice(0, 1).toUpperCase()}
          </span>
        }
      />

      <ul className="divide-y divide-slate-100 overflow-hidden rounded-2xl bg-white shadow-sm ring-1 ring-slate-200/70">
        <MenuRow icon="workspaces" title="Workspace & anggota" caption={current?.name} to="/app/workspace" />
        <MenuRow icon="wallet" title="Akun & dompet" to="/app/akun" />
        <MenuRow icon="category" title="Kategori" to="/app/kategori" />
        <MenuRow icon="scan" title="Scan struk" to="/app/scan" />
        <MenuRow icon="bell" title="Notifikasi" to="/app/notifikasi" />
        <MenuRow icon="lock" title="Ganti kata sandi" onClick={() => setSheet("password")} />
        <MenuRow icon="key" title="Passkey" caption="Masuk dengan sidik jari atau kunci layar" onClick={() => setSheet("passkey")} />
      </ul>

      <div className="mt-6 space-y-3">
        <ErrorBox error={logout.error ?? deleteAccount.error} />
        <Button variant="soft" className="w-full" busy={logout.isPending} onClick={() => logout.mutate()}>
          <Icon name="logout" className="text-lg" />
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

      <Modal open={sheet === "password"} title="Ganti kata sandi" onClose={() => setSheet(null)}>
        <ChangePassword />
      </Modal>
      <Modal open={sheet === "passkey"} title="Passkey" onClose={() => setSheet(null)}>
        <Passkeys />
      </Modal>
    </>
  );
}
