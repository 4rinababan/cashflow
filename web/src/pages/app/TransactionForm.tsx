import { useState, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import type { Direction, Transaction } from "../../api/schemas";
import { Button, ErrorBox, Field, SelectField } from "../../components/ui";
import { isoDate } from "../../lib/dates";
import { ValidationError } from "../../lib/errors";
import { minorToInput, parseAmountToMinor } from "../../lib/money";
import { useWorkspaceId } from "../../session/workspace";
import { keys, useAccounts, useCategories } from "./queries";

/** Starting values for a new transaction (a scanned receipt, or "+ Pemasukan"). */
export interface TransactionPrefill {
  direction?: Direction;
  amountMinor?: number;
  occurredAt?: string; // YYYY-MM-DD
  note?: string;
  categoryId?: string;
  receiptPhotoId?: string;
}

/**
 * Create or edit one transaction; existing === undefined means create,
 * starting from prefill when given. Nothing is saved until the user submits.
 */
export default function TransactionForm({
  existing,
  prefill,
  onDone,
  onSaved,
}: {
  existing?: Transaction;
  prefill?: TransactionPrefill;
  /** Called when the form closes: after saving, or on Batal. */
  onDone: () => void;
  /** Called only after a successful save, before onDone. */
  onSaved?: () => void;
}) {
  const w = useWorkspaceId();
  const queryClient = useQueryClient();
  const accounts = useAccounts();
  const categories = useCategories();

  const [direction, setDirection] = useState<Direction>(existing?.direction ?? prefill?.direction ?? "expense");
  const startMinor = existing?.amountMinor ?? prefill?.amountMinor;
  const [amount, setAmount] = useState(startMinor ? minorToInput(startMinor) : "");
  const [accountId, setAccountId] = useState(existing?.accountId ?? "");
  const [categoryId, setCategoryId] = useState(existing?.categoryId ?? prefill?.categoryId ?? "");
  const [occurredAt, setOccurredAt] = useState(existing?.occurredAt.slice(0, 10) ?? prefill?.occurredAt ?? isoDate(new Date()));
  const [note, setNote] = useState(existing?.note ?? prefill?.note ?? "");

  const activeAccounts = (accounts.data ?? []).filter((a) => !a.archived || a.id === existing?.accountId);
  const kindCategories = (categories.data ?? []).filter((c) => c.kind === direction && (!c.archived || c.id === existing?.categoryId));
  const account = accountId || activeAccounts[0]?.id || "";
  const category = kindCategories.some((c) => c.id === categoryId) ? categoryId : kindCategories[0]?.id || "";

  const save = useMutation({
    mutationFn: () => {
      const amountMinor = parseAmountToMinor(amount);
      if (amountMinor === null) throw new ValidationError("Nominal tidak valid. Contoh: 35000");
      if (!account) throw new ValidationError("Pilih akun.");
      if (!category) throw new ValidationError("Pilih kategori.");
      if (!/^\d{4}-\d{2}-\d{2}$/.test(occurredAt)) throw new ValidationError("Tanggal tidak valid.");
      if (note.length > 500) throw new ValidationError("Catatan maksimal 500 karakter.");
      const input = { accountId: account, categoryId: category, direction, amountMinor, occurredAt, note: note.trim() };
      return existing
        ? ledgerApi.updateTransaction(w, existing.id, input)
        : ledgerApi.createTransaction(w, { ...input, receiptPhotoId: prefill?.receiptPhotoId });
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.transactions(w) }),
        queryClient.invalidateQueries({ queryKey: keys.accounts(w) }),
        queryClient.invalidateQueries({ queryKey: keys.reports(w) }),
      ]);
      onSaved?.();
      onDone();
    },
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate();
  };

  return (
    <form onSubmit={submit} className="space-y-4" noValidate>
      <div className="grid grid-cols-2 gap-2 rounded-xl bg-slate-100 p-1" role="radiogroup" aria-label="Jenis transaksi">
        {(["expense", "income"] as const).map((d) => (
          <button
            key={d}
            type="button"
            role="radio"
            aria-checked={direction === d}
            onClick={() => setDirection(d)}
            className={`rounded-lg py-2 text-sm font-semibold ${
              direction === d ? (d === "expense" ? "bg-white text-expense shadow" : "bg-white text-income shadow") : "text-slate-500"
            }`}
          >
            {d === "expense" ? "Pengeluaran" : "Pemasukan"}
          </button>
        ))}
      </div>
      <Field label="Nominal (Rp)" value={amount} onChange={(e) => setAmount(e.target.value)} inputMode="decimal" placeholder="35000" autoFocus required />
      <div className="grid gap-4 sm:grid-cols-2">
        <SelectField label="Akun" value={account} onChange={(e) => setAccountId(e.target.value)}>
          {activeAccounts.map((a) => (
            <option key={a.id} value={a.id}>
              {a.name}
            </option>
          ))}
        </SelectField>
        <SelectField label="Kategori" value={category} onChange={(e) => setCategoryId(e.target.value)}>
          {kindCategories.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </SelectField>
      </div>
      <Field label="Tanggal" type="date" value={occurredAt} onChange={(e) => setOccurredAt(e.target.value)} required />
      <Field label="Catatan (opsional)" value={note} onChange={(e) => setNote(e.target.value)} maxLength={500} />
      <ErrorBox error={save.error ?? accounts.error ?? categories.error} />
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={onDone}>
          Batal
        </Button>
        <Button type="submit" busy={save.isPending}>
          Simpan
        </Button>
      </div>
    </form>
  );
}
