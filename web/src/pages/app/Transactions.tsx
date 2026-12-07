import { useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import type { Transaction } from "../../api/schemas";
import { Button, Card, Empty, ErrorBox, Loading, Modal, PageTitle, SelectField } from "../../components/ui";
import { isoDate } from "../../lib/dates";
import { useWorkspaceId } from "../../session/workspace";
import { keys, useAccounts, useCategories } from "./queries";
import TransactionForm from "./TransactionForm";
import TransactionList from "./TransactionList";

const PAGE = 50;

function monthOptions(count = 12) {
  const now = new Date();
  return Array.from({ length: count }, (_, i) => {
    const d = new Date(now.getFullYear(), now.getMonth() - i, 1);
    return {
      value: isoDate(d).slice(0, 7),
      label: new Intl.DateTimeFormat("id-ID", { month: "long", year: "numeric" }).format(d),
      from: isoDate(d),
      to: isoDate(new Date(d.getFullYear(), d.getMonth() + 1, 0)),
    };
  });
}

export default function Transactions() {
  const w = useWorkspaceId();
  const queryClient = useQueryClient();
  const months = monthOptions();
  const [month, setMonth] = useState("");
  const [accountId, setAccountId] = useState("");
  const [categoryId, setCategoryId] = useState("");
  const [offset, setOffset] = useState(0);
  const [editing, setEditing] = useState<Transaction | "new" | null>(null);

  const range = months.find((m) => m.value === month);
  const query = { accountId: accountId || undefined, categoryId: categoryId || undefined, from: range?.from, to: range?.to, limit: PAGE, offset };
  const list = useQuery({
    queryKey: [...keys.transactions(w), query],
    queryFn: () => ledgerApi.transactions(w, query),
    placeholderData: keepPreviousData,
  });
  const accounts = useAccounts();
  const categories = useCategories();

  const remove = useMutation({
    mutationFn: (t: Transaction) => ledgerApi.deleteTransaction(w, t.id),
    onSuccess: async () => {
      setEditing(null);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.transactions(w) }),
        queryClient.invalidateQueries({ queryKey: keys.accounts(w) }),
        queryClient.invalidateQueries({ queryKey: keys.reports(w) }),
      ]);
    },
  });

  const filter = (setter: (v: string) => void) => (e: React.ChangeEvent<HTMLSelectElement>) => {
    setter(e.target.value);
    setOffset(0);
  };
  const total = list.data?.total ?? 0;

  return (
    <>
      <PageTitle title="Transaksi" action={<Button onClick={() => setEditing("new")}>+ Transaksi</Button>} />
      <Card>
        <div className="grid gap-3 sm:grid-cols-3">
          <SelectField label="Bulan" value={month} onChange={filter(setMonth)}>
            <option value="">Semua waktu</option>
            {months.map((m) => (
              <option key={m.value} value={m.value}>
                {m.label}
              </option>
            ))}
          </SelectField>
          <SelectField label="Akun" value={accountId} onChange={filter(setAccountId)}>
            <option value="">Semua akun</option>
            {(accounts.data ?? []).map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </SelectField>
          <SelectField label="Kategori" value={categoryId} onChange={filter(setCategoryId)}>
            <option value="">Semua kategori</option>
            {(categories.data ?? []).map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </SelectField>
        </div>

        <div className="mt-4">
          {list.isLoading ? (
            <Loading />
          ) : list.error ? (
            <ErrorBox error={list.error} onRetry={() => void list.refetch()} />
          ) : list.data && list.data.items.length > 0 ? (
            <>
              <TransactionList items={list.data.items} accounts={accounts.data ?? []} categories={categories.data ?? []} onSelect={setEditing} />
              <div className="mt-4 flex items-center justify-between text-sm text-slate-500">
                <span>
                  {offset + 1}–{Math.min(offset + PAGE, total)} dari {total}
                </span>
                <div className="flex gap-2">
                  <Button variant="secondary" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>
                    Sebelumnya
                  </Button>
                  <Button variant="secondary" disabled={offset + PAGE >= total} onClick={() => setOffset(offset + PAGE)}>
                    Berikutnya
                  </Button>
                </div>
              </div>
            </>
          ) : (
            <Empty title="Tidak ada transaksi">{month || accountId || categoryId ? "Coba ubah filter." : "Catat transaksi pertama Anda."}</Empty>
          )}
        </div>
      </Card>

      <Modal open={editing !== null} title={editing === "new" ? "Transaksi baru" : "Ubah transaksi"} onClose={() => setEditing(null)}>
        {editing !== null && (
          <>
            <TransactionForm existing={editing === "new" ? undefined : editing} onDone={() => setEditing(null)} />
            {editing !== "new" && (
              <div className="mt-6 border-t border-slate-100 pt-4">
                <ErrorBox error={remove.error} />
                <Button
                  variant="danger"
                  className="mt-2 w-full"
                  busy={remove.isPending}
                  onClick={() => {
                    if (window.confirm("Hapus transaksi ini?")) remove.mutate(editing);
                  }}
                >
                  Hapus transaksi
                </Button>
              </div>
            )}
          </>
        )}
      </Modal>
    </>
  );
}
