import { useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import type { Direction, Transaction } from "../../api/schemas";
import { Button, Card, Empty, ErrorBox, Icon, Loading, Modal, PageHeader, Pills, SelectField, headerButtonClass } from "../../components/ui";
import { monthRange, shiftMonth } from "../../lib/dates";
import { useWorkspaceId } from "../../session/workspace";
import { MonthSwitcher } from "./MonthSwitcher";
import { keys, useAccounts, useCategories } from "./queries";
import TransactionForm from "./TransactionForm";
import TransactionList from "./TransactionList";

const PAGE = 50;

type DirectionFilter = "all" | Direction;
const directionOptions = [
  { value: "all", label: "Semua" },
  { value: "expense", label: "Pengeluaran" },
  { value: "income", label: "Pemasukan" },
] as const;

export default function Transactions() {
  const w = useWorkspaceId();
  const queryClient = useQueryClient();
  const [month, setMonth] = useState(() => shiftMonth(new Date(), 0));
  const [direction, setDirection] = useState<DirectionFilter>("all");
  const [accountId, setAccountId] = useState("");
  const [categoryId, setCategoryId] = useState("");
  const [offset, setOffset] = useState(0);
  const [editing, setEditing] = useState<Transaction | "new" | null>(null);

  const { from, to } = monthRange(month);
  const query = {
    accountId: accountId || undefined,
    categoryId: categoryId || undefined,
    direction: direction === "all" ? undefined : direction,
    from,
    to,
    limit: PAGE,
    offset,
  };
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

  // Any filter change starts again from the first page.
  const reset =
    <T,>(setter: (v: T) => void) =>
    (value: T) => {
      setter(value);
      setOffset(0);
    };
  const total = list.data?.total ?? 0;

  return (
    <>
      <PageHeader
        title="Transaksi"
        trailing={
          <button type="button" className={headerButtonClass} aria-label="Tambah transaksi" onClick={() => setEditing("new")}>
            <Icon name="add" />
          </button>
        }
      >
        <MonthSwitcher month={month} onChange={reset(setMonth)} />
      </PageHeader>

      <Pills label="Jenis transaksi" options={directionOptions} value={direction} onChange={reset(setDirection)} />

      <Card className="mt-4">
        <div className="grid grid-cols-2 gap-3">
          <SelectField label="Akun" value={accountId} onChange={(e) => reset(setAccountId)(e.target.value)}>
            <option value="">Semua akun</option>
            {(accounts.data ?? []).map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </SelectField>
          <SelectField label="Kategori" value={categoryId} onChange={(e) => reset(setCategoryId)(e.target.value)}>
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
            <Empty title="Tidak ada transaksi">{direction !== "all" || accountId || categoryId ? "Coba ubah filter." : "Belum ada transaksi di bulan ini."}</Empty>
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
