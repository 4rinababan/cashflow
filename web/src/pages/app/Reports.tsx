import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { reportsApi } from "../../api/reports";
import { Card, Empty, ErrorBox, Loading, PageTitle, SelectField } from "../../components/ui";
import { formatMonth, isoDate } from "../../lib/dates";
import { formatMoney } from "../../lib/money";
import { useWorkspaceId } from "../../session/workspace";
import { keys } from "./queries";

function lastMonths(count = 12) {
  const now = new Date();
  return Array.from({ length: count }, (_, i) => new Date(now.getFullYear(), now.getMonth() - i, 1));
}

export default function Reports() {
  const w = useWorkspaceId();
  const months = lastMonths();
  const [monthIndex, setMonthIndex] = useState(0);
  const start = months[monthIndex]!;
  const from = isoDate(start);
  const to = isoDate(new Date(start.getFullYear(), start.getMonth() + 1, 0));

  const summary = useQuery({ queryKey: [...keys.reports(w), "summary", from, to], queryFn: () => reportsApi.summary(w, from, to) });
  const byCategory = useQuery({ queryKey: [...keys.reports(w), "byCategory", from, to], queryFn: () => reportsApi.byCategory(w, from, to) });
  const trend = useQuery({ queryKey: [...keys.reports(w), "trend", 6], queryFn: () => reportsApi.monthlyTrend(w, 6) });

  const expenses = (byCategory.data ?? []).filter((c) => c.kind === "expense" && c.totalMinor > 0).sort((a, b) => b.totalMinor - a.totalMinor);
  const maxExpense = expenses[0]?.totalMinor ?? 1;
  const trendMax = Math.max(1, ...(trend.data ?? []).flatMap((p) => [p.incomeMinor, p.expenseMinor]));

  return (
    <>
      <PageTitle title="Laporan" />
      <div className="mb-4 max-w-xs">
        <SelectField label="Bulan" value={monthIndex} onChange={(e) => setMonthIndex(Number(e.target.value))}>
          {months.map((m, i) => (
            <option key={i} value={i}>
              {new Intl.DateTimeFormat("id-ID", { month: "long", year: "numeric" }).format(m)}
            </option>
          ))}
        </SelectField>
      </div>

      {summary.error ? (
        <ErrorBox error={summary.error} onRetry={() => void summary.refetch()} />
      ) : (
        <div className="grid gap-4 sm:grid-cols-3">
          {[
            ["Pemasukan", summary.data?.incomeMinor, "text-income"],
            ["Pengeluaran", summary.data?.expenseMinor, "text-expense"],
            ["Selisih", summary.data?.netMinor, "text-navy"],
          ].map(([label, value, color]) => (
            <Card key={label as string}>
              <p className="text-sm text-slate-500">{label as string}</p>
              <p className={`mt-1 text-2xl font-bold ${color as string}`}>{value === undefined ? "…" : formatMoney(value as number)}</p>
            </Card>
          ))}
        </div>
      )}

      <div className="mt-6 grid gap-6 lg:grid-cols-2">
        <Card>
          <h2 className="mb-4 font-semibold text-navy">Pengeluaran per kategori</h2>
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
          <h2 className="mb-1 font-semibold text-navy">Tren 6 bulan</h2>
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
                  <span className="text-[11px] text-slate-500">{formatMonth(p.month)}</span>
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>
    </>
  );
}
