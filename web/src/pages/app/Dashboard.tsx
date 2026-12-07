import { useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import { reportsApi } from "../../api/reports";
import type { Direction } from "../../api/schemas";
import { Button, Card, Empty, ErrorBox, Icon, Loading, Modal, PageHeader } from "../../components/ui";
import { formatMonthLong, monthRange } from "../../lib/dates";
import { formatMoney } from "../../lib/money";
import { useSession } from "../../session/session";
import { useWorkspaceId } from "../../session/workspace";
import { NotificationBell } from "./broadcasts";
import { keys, useAccounts, useCategories } from "./queries";
import TransactionForm from "./TransactionForm";
import TransactionList from "./TransactionList";
import PasskeyOffer from "./PasskeyOffer";
import { WorkspaceChip } from "./WorkspaceChip";

function MonthFigure({ direction, value }: { direction: Direction; value: number | undefined }) {
  const income = direction === "income";
  return (
    <div className="flex min-w-0 items-center gap-2.5">
      <span className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-[10px] ${income ? "bg-income/10 text-income" : "bg-expense/10 text-expense"}`}>
        <Icon name={income ? "income" : "expense"} className="text-lg" />
      </span>
      <div className="min-w-0">
        <p className="text-xs text-slate-500">{income ? "Pemasukan" : "Pengeluaran"}</p>
        <p className={`truncate font-bold ${income ? "text-income" : "text-expense"}`}>{value === undefined ? "…" : formatMoney(value)}</p>
      </div>
    </div>
  );
}

export default function Dashboard() {
  const w = useWorkspaceId();
  const { user } = useSession();
  const [params, setParams] = useSearchParams();
  const [adding, setAdding] = useState<Direction | null>(null);
  const { from, to } = monthRange();

  const summary = useQuery({ queryKey: [...keys.reports(w), "summary", from, to], queryFn: () => reportsApi.summary(w, from, to) });
  const recent = useQuery({
    queryKey: [...keys.transactions(w), { limit: 5, offset: 0 }],
    queryFn: () => ledgerApi.transactions(w, { limit: 5, offset: 0 }),
  });
  const accounts = useAccounts();
  const categories = useCategories();
  const active = (accounts.data ?? []).filter((a) => !a.archived);
  const total = active.reduce((sum, a) => sum + a.balanceMinor, 0);

  return (
    <>
      <PageHeader
        overlap
        eyebrow="Halo,"
        title={user?.displayName.split(" ")[0] ?? ""}
        leading={
          <span className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-white/20 md:bg-brand/10 md:text-brand">
            <Icon name="person" />
          </span>
        }
        trailing={
          <div className="flex items-center gap-2 md:hidden">
            <WorkspaceChip />
            <NotificationBell />
          </div>
        }
      />

      <Card className="relative -mt-[5.5rem] md:mt-0">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <p className="text-sm text-slate-500">Total saldo</p>
            <p className="truncate text-[1.65rem] font-extrabold text-navy">{accounts.isLoading ? "…" : formatMoney(total)}</p>
          </div>
          <Link to="/app/akun" className="rounded-full bg-brand/10 px-3 py-1 text-xs font-semibold text-brand-dark hover:bg-brand/15">
            Akun
          </Link>
        </div>
        <div className="my-4 h-px bg-slate-100" />
        <div className="grid grid-cols-2 gap-3">
          <MonthFigure direction="income" value={summary.data?.incomeMinor} />
          <MonthFigure direction="expense" value={summary.data?.expenseMinor} />
        </div>
        <p className="mt-3 text-xs text-slate-500">Bulan {formatMonthLong(new Date())}</p>
      </Card>
      <div className="mt-3">
        <ErrorBox error={summary.error ?? accounts.error} onRetry={() => void Promise.all([summary.refetch(), accounts.refetch()])} />
      </div>

      {params.get("baru") === "1" && (
        <div className="mt-4">
          <PasskeyOffer onClose={() => setParams({}, { replace: true })} />
        </div>
      )}

      <div className="mt-4 grid grid-cols-2 gap-3 md:max-w-md">
        <Button onClick={() => setAdding("expense")}>+ Pengeluaran</Button>
        <Button variant="soft" onClick={() => setAdding("income")}>
          + Pemasukan
        </Button>
      </div>

      <h2 className="mb-2.5 mt-6 font-semibold text-navy">Akun saya</h2>
      {accounts.isLoading ? (
        <Loading />
      ) : active.length === 0 ? (
        <p className="text-sm text-slate-500">
          Belum ada akun.{" "}
          <Link to="/app/akun" className="font-semibold text-brand underline">
            Tambah akun
          </Link>
        </p>
      ) : (
        <ul className="-mx-4 flex snap-x gap-3 overflow-x-auto px-4 pb-1 md:mx-0 md:grid md:grid-cols-3 md:overflow-visible md:px-0 lg:grid-cols-4">
          {active.map((a) => (
            <li key={a.id} className="w-40 shrink-0 snap-start md:w-auto">
              <Link to="/app/akun" className="block rounded-[18px] bg-white p-3.5 shadow-[0_3px_8px_rgba(26,76,122,0.06)] ring-1 ring-slate-200/70 hover:ring-brand/30">
                <Icon name="wallet" className="text-xl text-brand" />
                <p className="mt-1.5 truncate text-xs text-slate-500">{a.name}</p>
                <p className="truncate font-bold text-navy">{formatMoney(a.balanceMinor, a.currency)}</p>
              </Link>
            </li>
          ))}
        </ul>
      )}

      <div className="mb-2.5 mt-6 flex items-center justify-between">
        <h2 className="font-semibold text-navy">Transaksi terbaru</h2>
        <Link to="/app/transaksi" className="text-sm font-semibold text-brand hover:underline">
          Lihat semua
        </Link>
      </div>
      <section className="rounded-2xl bg-white p-2 shadow-sm ring-1 ring-slate-200/70">
        {recent.isLoading ? (
          <Loading />
        ) : recent.error ? (
          <ErrorBox error={recent.error} onRetry={() => void recent.refetch()} />
        ) : recent.data && recent.data.items.length > 0 ? (
          <TransactionList items={recent.data.items} accounts={accounts.data ?? []} categories={categories.data ?? []} />
        ) : (
          <div className="p-3">
            <Empty title="Belum ada transaksi">Catat yang pertama dengan + Pengeluaran, atau scan struk.</Empty>
          </div>
        )}
      </section>

      <Modal open={adding !== null} title={adding === "income" ? "Pemasukan baru" : "Pengeluaran baru"} onClose={() => setAdding(null)}>
        {adding !== null && <TransactionForm key={adding} prefill={{ direction: adding }} onDone={() => setAdding(null)} />}
      </Modal>
    </>
  );
}
