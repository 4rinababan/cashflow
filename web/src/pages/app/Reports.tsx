import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { reportsApi } from "../../api/reports";
import { Card, Empty, ErrorBox, Icon, Loading, PageHeader } from "../../components/ui";
import { formatMonth, monthRange, shiftMonth } from "../../lib/dates";
import { formatMoney } from "../../lib/money";
import { useWorkspaceId } from "../../session/workspace";
import { MonthSwitcher } from "./MonthSwitcher";
import { keys } from "./queries";

export default function Reports() {
  const w = useWorkspaceId();
  const [month, setMonth] = useState(() => shiftMonth(new Date(), 0));
  const { from, to } = monthRange(month);

  const summary = useQuery({ queryKey: [...keys.reports(w), "summary", from, to], queryFn: () => reportsApi.summary(w, from, to) });
  const byCategory = useQuery({ queryKey: [...keys.reports(w), "byCategory", from, to], queryFn: () => reportsApi.byCategory(w, from, to) });
  const trend = useQuery({ queryKey: [...keys.reports(w), "trend", 6], queryFn: () => reportsApi.monthlyTrend(w, 6) });

  const expenses = (byCategory.data ?? []).filter((c) => c.kind === "expense" && c.totalMinor > 0).sort((a, b) => b.totalMinor - a.totalMinor);
  const maxExpense = expenses[0]?.totalMinor ?? 1;
  const trendMax = Math.max(1, ...(trend.data ?? []).flatMap((p) => [p.incomeMinor, p.expenseMinor]));

  return (
    <>
      <PageHeader title="Laporan">
        <MonthSwitcher month={month} onChange={setMonth} />
      </PageHeader>

      <Card>
        {summary.error ? (
          <ErrorBox error={summary.error} onRetry={() => void summary.refetch()} />
        ) : (
          <>
            <p className="text-sm text-slate-500">Selisih bulan ini</p>
            <p className={`text-[1.65rem] font-extrabold ${(summary.data?.netMinor ?? 0) < 0 ? "text-expense" : "text-income"}`}>
              {summary.data ? formatMoney(summary.data.netMinor) : "…"}
            </p>
            <div className="my-4 h-px bg-slate-100" />
            <dl className="grid grid-cols-3 gap-3 text-sm">
              <div>
                <dt className="text-xs text-slate-500">Pemasukan</dt>
                <dd className="truncate font-bold text-income">{summary.data ? formatMoney(summary.data.incomeMinor) : "…"}</dd>
              </div>
              <div>
                <dt className="text-xs text-slate-500">Pengeluaran</dt>
                <dd className="truncate font-bold text-expense">{summary.data ? formatMoney(summary.data.expenseMinor) : "…"}</dd>
              </div>
              <div className="text-right">
                <dt className="text-xs text-slate-500">Transaksi</dt>
                <dd className="font-bold text-navy">{summary.data?.transactionCount ?? "…"}</dd>
              </div>
            </dl>
          </>
        )}
      </Card>

      <div className="mt-4 grid gap-4 lg:grid-cols-2">
        <Card>
          <h2 className="mb-4 flex items-center gap-2 font-semibold text-navy">
            <Icon name="pieChart" className="text-xl text-brand" />
            Pengeluaran per kategori
          </h2>
          {byCategory.isLoading ? (
            <Loading />
          ) : byCategory.error ? (
            <ErrorBox error={byCategory.error} onRetry={() => void byCategory.refetch()} />
          ) : expenses.length === 0 ? (
            <Empty title="Belum ada pengeluaran bulan ini" />
          ) : (
            <ul className="space-y-3">
              {expenses.map((c) => (
                <li key={c.categoryId}>
                  <div className="flex justify-between text-sm">
                    <span className="font-medium text-slate-700">{c.categoryName}</span>
                    <span className="text-slate-600">{formatMoney(c.totalMinor)}</span>
                  </div>
                  <div className="mt-1 h-2 rounded-full bg-slate-100">
                    <div className="h-2 rounded-full bg-brand" style={{ width: `${Math.max(2, (c.totalMinor / maxExpense) * 100)}%` }} />
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Card>

        <Card>
          <h2 className="mb-1 flex items-center gap-2 font-semibold text-navy">
            <Icon name="insights" className="text-xl text-brand" />
            Tren 6 bulan
          </h2>
          <p className="mb-4 flex gap-4 text-xs text-slate-500">
            <span>
              <span className="mr-1 inline-block h-2 w-2 rounded-full bg-income" />
              Pemasukan
            </span>
            <span>
              <span className="mr-1 inline-block h-2 w-2 rounded-full bg-expense" />
              Pengeluaran
            </span>
          </p>
          {trend.isLoading ? (
            <Loading />
          ) : trend.error ? (
            <ErrorBox error={trend.error} onRetry={() => void trend.refetch()} />
          ) : (trend.data ?? []).length === 0 ? (
            <Empty title="Belum ada data" />
          ) : (
            <div className="flex h-48 items-end gap-3">
              {(trend.data ?? []).map((p) => (
                <div key={p.month} className="flex flex-1 flex-col items-center gap-1">
                  <div className="flex h-40 w-full items-end justify-center gap-1">
                    <div
                      className="w-1/3 rounded-t bg-income"
                      style={{ height: `${(p.incomeMinor / trendMax) * 100}%` }}
                      title={`Pemasukan ${formatMoney(p.incomeMinor)}`}
                    />
                    <div
                      className="w-1/3 rounded-t bg-expense"
                      style={{ height: `${(p.expenseMinor / trendMax) * 100}%` }}
                      title={`Pengeluaran ${formatMoney(p.expenseMinor)}`}
                    />
                  </div>
                  <span className="whitespace-pre-line text-center text-[11px] leading-tight text-slate-500">{formatMonth(p.month).replace(" ", "\n")}</span>
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>
    </>
  );
}
