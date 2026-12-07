import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import { reportsApi } from "../../api/reports";
import { Button, Card, Empty, ErrorBox, Loading, Modal, PageTitle } from "../../components/ui";
import { monthRange } from "../../lib/dates";
import { formatMoney } from "../../lib/money";
import { useSession } from "../../session/session";
import { useWorkspaceId } from "../../session/workspace";
import { keys, useAccounts, useCategories } from "./queries";
import TransactionForm from "./TransactionForm";
import TransactionList from "./TransactionList";
import PasskeyOffer from "./PasskeyOffer";

export default function Dashboard() {
  const w = useWorkspaceId();
  const { user } = useSession();
  const [params, setParams] = useSearchParams();
  const [adding, setAdding] = useState(false);
  const { from, to } = monthRange();

  const summary = useQuery({ queryKey: [...keys.reports(w), "summary", from, to], queryFn: () => reportsApi.summary(w, from, to) });
  const recent = useQuery({
    queryKey: [...keys.transactions(w), { limit: 5, offset: 0 }],
    queryFn: () => ledgerApi.transactions(w, { limit: 5, offset: 0 }),
  });
  const accounts = useAccounts();
  const categories = useCategories();
  const total = (accounts.data ?? []).filter((a) => !a.archived).reduce((sum, a) => sum + a.balanceMinor, 0);

  return (
    <>
      <PageTitle title={`Halo, ${user?.displayName.split(" ")[0] ?? ""}`} action={<Button onClick={() => setAdding(true)}>+ Transaksi</Button>} />

      {params.get("baru") === "1" && <PasskeyOffer onClose={() => setParams({}, { replace: true })} />}

      <div className="grid gap-4 sm:grid-cols-3">
        <div className="rounded-2xl bg-gradient-to-br from-brand-light to-brand-dark p-5 text-white shadow-lg sm:col-span-3 lg:col-span-1">
          <p className="text-sm opacity-80">Total saldo</p>
          <p className="mt-1 text-3xl font-extrabold">{accounts.isLoading ? "…" : formatMoney(total)}</p>
        </div>
        <Card>
          <p className="text-sm text-slate-500">Pemasukan bulan ini</p>
          <p className="mt-1 text-2xl font-bold text-income">{summary.data ? formatMoney(summary.data.incomeMinor) : "…"}</p>
        </Card>
        <Card>
          <p className="text-sm text-slate-500">Pengeluaran bulan ini</p>
          <p className="mt-1 text-2xl font-bold text-expense">{summary.data ? formatMoney(summary.data.expenseMinor) : "…"}</p>
        </Card>
      </div>
      <div className="mt-3">
        <ErrorBox error={summary.error ?? accounts.error} onRetry={() => void Promise.all([summary.refetch(), accounts.refetch()])} />
      </div>

      <Card className="mt-6">
        <div className="mb-2 flex items-center justify-between">
          <h2 className="font-semibold text-navy">Transaksi terbaru</h2>
          <Link to="/app/transaksi" className="text-sm font-semibold text-brand hover:underline">
            Lihat semua
          </Link>
        </div>
        {recent.isLoading ? (
          <Loading />
        ) : recent.error ? (
          <ErrorBox error={recent.error} onRetry={() => void recent.refetch()} />
        ) : recent.data && recent.data.items.length > 0 ? (
          <TransactionList items={recent.data.items} accounts={accounts.data ?? []} categories={categories.data ?? []} />
        ) : (
          <Empty title="Belum ada transaksi">Catat transaksi pertama Anda dengan tombol + Transaksi.</Empty>
        )}
      </Card>

      <Modal open={adding} title="Transaksi baru" onClose={() => setAdding(false)}>
        <TransactionForm onDone={() => setAdding(false)} />
      </Modal>
    </>
  );
}
