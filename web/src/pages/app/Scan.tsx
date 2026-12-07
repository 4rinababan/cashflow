import { useState, type ChangeEvent } from "react";
import { Link } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { receiptsApi } from "../../api/receipts";
import type { ReceiptDraft } from "../../api/schemas";
import { Button, Card, Icon, Modal, PageHeader, Spinner, type IconName } from "../../components/ui";
import { prepareReceiptImage } from "../../lib/image";
import { formatMoney } from "../../lib/money";
import { useWorkspaceId } from "../../session/workspace";
import { useCategories } from "./queries";
import { prefillFromDraft, scanErrorMessage } from "./receiptDraft";
import TransactionForm, { type TransactionPrefill } from "./TransactionForm";

function PickButton({ icon, label, camera, primary, onPick }: { icon: IconName; label: string; camera?: boolean; primary?: boolean; onPick: (e: ChangeEvent<HTMLInputElement>) => void }) {
  return (
    <label
      className={`flex cursor-pointer flex-col items-center gap-1.5 rounded-2xl px-4 py-4 text-sm font-semibold transition has-[input:focus-visible]:outline-2 has-[input:focus-visible]:outline-offset-2 has-[input:focus-visible]:outline-brand ${
        primary ? "bg-brand text-white hover:bg-brand-dark" : "bg-brand/10 text-brand-dark hover:bg-brand/15"
      }`}
    >
      <input type="file" accept="image/*" capture={camera ? "environment" : undefined} className="sr-only" onChange={onPick} />
      <Icon name={icon} className="text-3xl" />
      {label}
    </label>
  );
}

const tips = ["Total dan tanggal terlihat jelas", "Foto di tempat terang, tidak buram", "Satu struk untuk satu foto"];

/**
 * Receipt scan, like the Android Scan page: take or pick a photo, the AI
 * reads it, and the result opens in the normal transaction form for the
 * user to check. Nothing is saved without pressing Simpan.
 */
export default function Scan() {
  const w = useWorkspaceId();
  const categories = useCategories();
  const [form, setForm] = useState<{ prefill?: TransactionPrefill; draft?: ReceiptDraft } | null>(null);
  const [saved, setSaved] = useState(false);

  const scan = useMutation({
    mutationFn: async (file: File) => receiptsApi.scan(w, await prepareReceiptImage(file)),
    onSuccess: (draft) => setForm({ draft, prefill: prefillFromDraft(draft, categories.data ?? []) }),
  });

  const onPick = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = ""; // picking the same photo again still fires change
    if (!file) return;
    setSaved(false);
    scan.mutate(file);
  };

  const draft = form?.draft;
  return (
    <>
      <PageHeader title="Scan struk" eyebrow="AI membaca struk untuk Anda" />

      <Card>
        <div className="flex flex-col items-center text-center">
          <span className="flex h-16 w-16 items-center justify-center rounded-full bg-brand/10 text-brand">
            <Icon name="scan" className="text-4xl" />
          </span>
          <h2 className="mt-3 text-lg font-bold text-navy">Foto struk belanja</h2>
          <p className="mt-1 max-w-sm text-sm text-slate-500">Toko, tanggal, dan total diisi otomatis. Anda cek dulu sebelum disimpan.</p>
        </div>

        {scan.isPending ? (
          <div className="mt-5 flex items-center justify-center gap-3 rounded-2xl bg-brand/5 py-6 text-brand" role="status">
            <Spinner />
            <span className="text-sm font-semibold">AI sedang membaca struk…</span>
          </div>
        ) : (
          <div className="mt-5 grid grid-cols-2 gap-3">
            <PickButton icon="camera" label="Kamera" camera primary onPick={onPick} />
            <PickButton icon="gallery" label="Galeri" onPick={onPick} />
          </div>
        )}

        {scan.error && (
          <div role="alert" className="mt-4 flex items-start gap-2 rounded-xl bg-red-50 px-4 py-3 text-sm text-red-700">
            <Icon name="error" className="text-lg" />
            <span>{scanErrorMessage(scan.error)}</span>
          </div>
        )}
        {saved && (
          <p role="status" className="mt-4 flex items-center gap-2 rounded-xl bg-emerald-50 px-4 py-3 text-sm text-emerald-700">
            <Icon name="check" className="text-lg" />
            <span className="flex-1">Transaksi tersimpan.</span>
            <Link to="/app/transaksi" className="font-semibold underline">
              Lihat
            </Link>
          </p>
        )}

        <Button variant="ghost" className="mt-3 w-full" onClick={() => setForm({})}>
          Isi manual tanpa foto
        </Button>
      </Card>

      <Card className="mt-4">
        <h2 className="mb-3 font-semibold text-navy">Biar terbaca sempurna</h2>
        <ul className="space-y-2.5 text-sm text-slate-600">
          {tips.map((t) => (
            <li key={t} className="flex items-center gap-2.5">
              <Icon name="check" className="text-lg text-income" />
              {t}
            </li>
          ))}
        </ul>
      </Card>

      <Modal open={form !== null} title={draft ? "Cek hasil scan" : "Transaksi baru"} onClose={() => setForm(null)}>
        {form !== null && (
          <>
            {draft && (
              <div className="mb-4 rounded-xl bg-slate-50 px-4 py-3 text-sm">
                <p className="font-semibold text-navy">{draft.merchant || "Struk"}</p>
                <p className="text-slate-500">
                  Total terbaca {formatMoney(draft.totalMinor, draft.currency)}
                  {draft.lineItems.length > 0 ? ` · ${draft.lineItems.length} item` : ""}
                </p>
                {draft.confidence < 0.6 && (
                  <p className="mt-2 flex items-center gap-1.5 text-amber-700">
                    <Icon name="warning" className="text-base" />
                    AI kurang yakin. Cek nominal dan tanggal dengan teliti.
                  </p>
                )}
              </div>
            )}
            <TransactionForm prefill={form.prefill} onSaved={() => setSaved(true)} onDone={() => setForm(null)} />
          </>
        )}
      </Modal>
    </>
  );
}
