import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import type { Account } from "../../api/schemas";
import { Button, Card, Empty, ErrorBox, Loading, Icon, Modal, PageHeader, headerButtonClass } from "../../components/ui";
import { formatMoney } from "../../lib/money";
import { useWorkspaceId } from "../../session/workspace";
import NameForm, { validName } from "./NameForm";
import { keys, useAccounts } from "./queries";

export default function Accounts() {
  const w = useWorkspaceId();
  const queryClient = useQueryClient();
  const accounts = useAccounts();
  const [editing, setEditing] = useState<Account | "new" | null>(null);

  const invalidate = () => queryClient.invalidateQueries({ queryKey: keys.accounts(w) });
  const save = useMutation({
    mutationFn: (name: string) =>
      editing === "new" || editing === null
        ? ledgerApi.createAccount(w, validName(name), "IDR")
        : ledgerApi.updateAccount(w, editing.id, { name: validName(name) }),
    onSuccess: async () => {
      await invalidate();
      setEditing(null);
    },
  });
  const archive = useMutation({
    mutationFn: (a: Account) => ledgerApi.updateAccount(w, a.id, { archived: !a.archived }),
    onSuccess: invalidate,
  });

  return (
    <>
      <PageHeader
        title="Akun & dompet"
        back="/app/profil"
        trailing={
          <button
            type="button"
            className={headerButtonClass}
            aria-label="Tambah akun"
            onClick={() => {
              save.reset();
              setEditing("new");
            }}
          >
            <Icon name="add" />
          </button>
        }
      />
      <Card>
        {accounts.isLoading ? (
          <Loading />
        ) : accounts.error ? (
          <ErrorBox error={accounts.error} onRetry={() => void accounts.refetch()} />
        ) : (accounts.data ?? []).length === 0 ? (
          <Empty title="Belum ada akun">Tambahkan dompet, rekening bank, atau e-wallet.</Empty>
        ) : (
          <ul className="divide-y divide-slate-100">
            {(accounts.data ?? []).map((a) => (
              <li key={a.id} className={`flex flex-wrap items-center gap-3 py-3 ${a.archived ? "opacity-60" : ""}`}>
                <span className="min-w-0 flex-1">
                  <span className="block font-medium text-slate-800">
                    {a.name} {a.archived && <span className="ml-1 rounded bg-slate-100 px-1.5 py-0.5 text-xs text-slate-500">diarsipkan</span>}
                  </span>
                  <span className={`text-sm ${a.balanceMinor < 0 ? "text-expense" : "text-slate-500"}`}>{formatMoney(a.balanceMinor, a.currency)}</span>
                </span>
                <Button
                  variant="ghost"
                  onClick={() => {
                    save.reset();
                    setEditing(a);
                  }}
                >
                  Ubah
                </Button>
                <Button variant="ghost" busy={archive.isPending && archive.variables?.id === a.id} onClick={() => archive.mutate(a)}>
                  {a.archived ? "Pulihkan" : "Arsipkan"}
                </Button>
              </li>
            ))}
          </ul>
        )}
        <div className="mt-3">
          <ErrorBox error={archive.error} />
        </div>
      </Card>
      <Modal open={editing !== null} title={editing === "new" ? "Akun baru" : "Ubah akun"} onClose={() => setEditing(null)}>
        <NameForm
          key={editing === "new" ? "new" : editing?.id}
          initial={editing && editing !== "new" ? editing.name : ""}
          onSave={(name) => save.mutate(name)}
          busy={save.isPending}
          error={save.error}
          onCancel={() => setEditing(null)}
        />
      </Modal>
    </>
  );
}

