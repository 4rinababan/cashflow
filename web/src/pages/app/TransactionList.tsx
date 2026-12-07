import type { Account, Category, Transaction } from "../../api/schemas";
import { Icon } from "../../components/ui";
import { formatDay } from "../../lib/dates";
import { formatMoney } from "../../lib/money";

export default function TransactionList({
  items,
  accounts,
  categories,
  onSelect,
}: {
  items: Transaction[];
  accounts: Account[];
  categories: Category[];
  onSelect?: (t: Transaction) => void;
}) {
  const accountName = new Map(accounts.map((a) => [a.id, a.name]));
  const categoryName = new Map(categories.map((c) => [c.id, c.name]));
  return (
    <ul className="divide-y divide-slate-100">
      {items.map((t) => {
        const income = t.direction === "income";
        const content = (
          <>
            <span
              className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-xl ${income ? "bg-income/10 text-income" : "bg-expense/10 text-expense"}`}
            >
              <Icon name={income ? "income" : "expense"} className="text-xl" />
            </span>
            <span className="min-w-0 flex-1">
              <span className="block truncate font-medium text-slate-800">{t.note || categoryName.get(t.categoryId) || "Transaksi"}</span>
              <span className="block truncate text-xs text-slate-500">
                {categoryName.get(t.categoryId) ?? "—"} · {accountName.get(t.accountId) ?? "—"} · {formatDay(t.occurredAt)}
              </span>
            </span>
            <span className={`shrink-0 font-semibold ${income ? "text-income" : "text-expense"}`}>
              {income ? "+" : "-"}
              {formatMoney(t.amountMinor, t.currency)}
            </span>
          </>
        );
        return (
          <li key={t.id}>
            {onSelect ? (
              <button type="button" onClick={() => onSelect(t)} className="flex w-full items-center gap-3 rounded-xl px-2 py-3 text-left hover:bg-slate-50">
                {content}
              </button>
            ) : (
              <div className="flex items-center gap-3 px-2 py-3">{content}</div>
            )}
          </li>
        );
      })}
    </ul>
  );
}
