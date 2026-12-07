import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { workspacesApi } from "../../api/workspaces";
import type { Member } from "../../api/schemas";
import { Button, Card, Empty, ErrorBox, Field, Loading, Modal, PageHeader } from "../../components/ui";
import { normalizePhone } from "../../lib/phone";
import { useSession } from "../../session/session";
import { useWorkspace, workspacesKey } from "../../session/workspace";
import NameForm, { validName } from "./NameForm";
import { keys } from "./queries";

function InviteForm({ workspaceId, onDone }: { workspaceId: string; onDone: (phone: string) => void }) {
  const [phone, setPhone] = useState("");
  const invite = useMutation({
    mutationFn: () => workspacesApi.invite(workspaceId, normalizePhone(phone)),
    onSuccess: (inv) => onDone(inv.phone),
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    invite.mutate();
  };
  return (
    <form onSubmit={submit} className="space-y-4" noValidate>
      <Field label="Nomor HP" value={phone} onChange={(e) => setPhone(e.target.value)} inputMode="tel" placeholder="0812 3456 7890" autoFocus required />
      <p className="text-sm text-slate-500">Pemilik nomor ini menerima undangan setelah masuk atau daftar di Catetin dengan nomor tersebut.</p>
      <ErrorBox error={invite.error} />
      <div className="flex justify-end">
        <Button type="submit" busy={invite.isPending}>
          Undang
        </Button>
      </div>
    </form>
  );
}

export default function Workspaces() {
  const { user } = useSession();
  const { workspaces, current, select } = useWorkspace();
  const queryClient = useQueryClient();
  const [dialog, setDialog] = useState<"create" | "rename" | "invite" | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const isOwner = current?.role === "owner";
  const w = current!.id;

  const members = useQuery({ queryKey: keys.members(w), queryFn: () => workspacesApi.members(w) });
  const invites = useQuery({ queryKey: ["invites", user?.id], queryFn: workspacesApi.myInvites });

  const refreshWorkspaces = () => queryClient.invalidateQueries({ queryKey: workspacesKey });
  const create = useMutation({
    mutationFn: (name: string) => workspacesApi.create(validName(name)),
    onSuccess: async (ws) => {
      await refreshWorkspaces();
      select(ws.id);
      setDialog(null);
    },
  });
  const rename = useMutation({
    mutationFn: (name: string) => workspacesApi.rename(w, validName(name)),
    onSuccess: async () => {
      await refreshWorkspaces();
      setDialog(null);
    },
  });
  const accept = useMutation({
    mutationFn: workspacesApi.acceptInvite,
    onSuccess: async (ws) => {
      await Promise.all([refreshWorkspaces(), queryClient.invalidateQueries({ queryKey: ["invites"] })]);
      select(ws.id);
      setNotice(`Anda bergabung ke ${ws.name}.`);
    },
  });
  const removeMember = useMutation({
    mutationFn: (m: Member) => workspacesApi.removeMember(w, m.userId),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.members(w) }),
  });

  return (
    <>
      <PageHeader title="Workspace & anggota" back="/app/profil" />
      {notice && (
        <p role="status" className="mb-4 rounded-xl bg-emerald-50 px-4 py-3 text-sm text-emerald-700">
          {notice}
        </p>
      )}

      {(invites.data ?? []).length > 0 && (
        <Card className="mb-6 ring-brand/30">
          <h2 className="mb-3 font-semibold text-navy">Undangan untuk Anda</h2>
          <ul className="space-y-2">
            {(invites.data ?? []).map((inv) => (
              <li key={inv.id} className="flex items-center justify-between gap-3 rounded-xl bg-brand/5 px-4 py-3">
                <span className="font-medium text-slate-800">{inv.workspaceName ?? "Workspace"}</span>
                <Button busy={accept.isPending && accept.variables === inv.id} onClick={() => accept.mutate(inv.id)}>
                  Terima
                </Button>
              </li>
            ))}
          </ul>
          <div className="mt-2">
            <ErrorBox error={accept.error} />
          </div>
        </Card>
      )}
      <ErrorBox error={invites.error} onRetry={() => void invites.refetch()} />

      <div className="grid gap-6 lg:grid-cols-2">
        <Card>
          <div className="mb-2 flex items-center justify-between">
            <h2 className="font-semibold text-navy">Workspace Anda</h2>
            <Button
              variant="ghost"
              onClick={() => {
                create.reset();
                setDialog("create");
              }}
            >
              + Baru
            </Button>
          </div>
          <ul className="divide-y divide-slate-100">
            {workspaces.map((ws) => (
              <li key={ws.id}>
                <button type="button" onClick={() => select(ws.id)} className="flex w-full items-center justify-between rounded-xl px-2 py-3 text-left hover:bg-slate-50">
                  <span>
                    <span className="block font-medium text-slate-800">{ws.name}</span>
                    <span className="text-xs text-slate-500">{ws.role === "owner" ? "Pemilik" : "Anggota"}</span>
                  </span>
                  {ws.id === w && <span className="text-sm font-semibold text-brand">✓ Aktif</span>}
                </button>
              </li>
            ))}
          </ul>
        </Card>

        <Card>
          <div className="mb-2 flex items-center justify-between gap-2">
            <h2 className="truncate font-semibold text-navy">Anggota {current?.name}</h2>
            {isOwner && (
              <div className="flex gap-1">
                <Button
                  variant="ghost"
                  onClick={() => {
                    rename.reset();
                    setDialog("rename");
                  }}
                >
                  Ganti nama
                </Button>
                <Button variant="ghost" onClick={() => setDialog("invite")}>
                  + Undang
                </Button>
              </div>
            )}
          </div>
          {members.isLoading ? (
            <Loading />
          ) : members.error ? (
            <ErrorBox error={members.error} onRetry={() => void members.refetch()} />
          ) : (members.data ?? []).length === 0 ? (
            <Empty title="Belum ada anggota" />
          ) : (
            <ul className="divide-y divide-slate-100">
              {(members.data ?? []).map((m) => (
                <li key={m.userId} className="flex items-center gap-3 py-3">
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium text-slate-800">{m.displayName}</span>
                    <span className="block truncate text-xs text-slate-500">{m.phone}</span>
                  </span>
                  <span className="text-xs text-slate-500">{m.role === "owner" ? "Pemilik" : "Anggota"}</span>
                  {isOwner && m.role !== "owner" && (
                    <Button
                      variant="ghost"
                      busy={removeMember.isPending && removeMember.variables?.userId === m.userId}
                      onClick={() => {
                        if (window.confirm(`Keluarkan ${m.displayName} dari workspace ini?`)) removeMember.mutate(m);
                      }}
                    >
                      Keluarkan
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}
          <ErrorBox error={removeMember.error} />
        </Card>
      </div>

      <Modal open={dialog === "create"} title="Workspace baru" onClose={() => setDialog(null)}>
        <NameForm key="create" initial="" onSave={(n) => create.mutate(n)} busy={create.isPending} error={create.error} onCancel={() => setDialog(null)} />
      </Modal>
      <Modal open={dialog === "rename"} title="Ganti nama workspace" onClose={() => setDialog(null)}>
        <NameForm key={`rename-${w}`} initial={current?.name ?? ""} onSave={(n) => rename.mutate(n)} busy={rename.isPending} error={rename.error} onCancel={() => setDialog(null)} />
      </Modal>
      <Modal open={dialog === "invite"} title="Undang anggota" onClose={() => setDialog(null)}>
        {dialog === "invite" && (
          <InviteForm
            workspaceId={w}
            onDone={(phone) => {
              setDialog(null);
              setNotice(`Undangan dibuat untuk ${phone}.`);
            }}
          />
        )}
      </Modal>
    </>
  );
}
