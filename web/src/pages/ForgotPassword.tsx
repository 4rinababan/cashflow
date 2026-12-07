import { useState, type FormEvent } from "react";
import { Link, Navigate } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { authApi } from "../api/auth";
import type { ResetStarted } from "../api/schemas";
import { Button, ErrorBox, Field, PasswordField } from "../components/ui";
import { ValidationError } from "../lib/errors";
import { normalizePhone } from "../lib/phone";
import { useSession } from "../session/session";
import AuthShell from "./AuthShell";
import { useWhatsAppPoll, WhatsAppCodePanel } from "./WhatsAppVerify";

/** Forgotten password: the new one takes effect once "RESET <code>" arrives from the number. */
export default function ForgotPassword() {
  const { status } = useSession();
  const [form, setForm] = useState({ phone: "", password: "", confirm: "" });
  const [reset, setReset] = useState<ResetStarted | null>(null);
  const pollError = useWhatsAppPoll(reset, authApi.completePasswordReset, () => setReset(null));

  const start = useMutation({
    mutationFn: () => {
      if (form.password.length < 8) throw new ValidationError("Kata sandi minimal 8 karakter.");
      if (form.password !== form.confirm) throw new ValidationError("Konfirmasi kata sandi tidak sama.");
      return authApi.startPasswordReset(normalizePhone(form.phone), form.password);
    },
    onSuccess: (started) => {
      setForm((f) => ({ ...f, password: "", confirm: "" }));
      setReset(started);
    },
  });

  if (status === "signedIn") return <Navigate to="/app" replace />;

  if (reset) {
    return (
      <AuthShell title="Verifikasi nomor HP" subtitle="Kirim pesan berikut ke WhatsApp Catetin dari nomor akun Anda. Kata sandi baru aktif setelah pesan diterima.">
        <WhatsAppCodePanel message={`RESET ${reset.code}`} waLink={reset.waLink} pollError={pollError} onBack={() => setReset(null)} />
      </AuthShell>
    );
  }

  const set = (key: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [key]: e.target.value }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    start.mutate();
  };

  return (
    <AuthShell title="Lupa kata sandi" subtitle="Buat kata sandi baru, lalu konfirmasi lewat satu pesan WhatsApp dari nomor akun Anda.">
      <form onSubmit={submit} className="space-y-4" noValidate>
        <Field label="Nomor HP (WhatsApp)" value={form.phone} onChange={set("phone")} placeholder="0812 3456 7890" inputMode="tel" autoComplete="tel" maxLength={20} required />
        <PasswordField label="Kata sandi baru" value={form.password} onChange={set("password")} autoComplete="new-password" hint="Minimal 8 karakter." required />
        <PasswordField label="Ulangi kata sandi baru" value={form.confirm} onChange={set("confirm")} autoComplete="new-password" required />
        <ErrorBox error={start.error ?? pollError} />
        <Button type="submit" className="w-full" busy={start.isPending}>
          Lanjut verifikasi WhatsApp
        </Button>
      </form>
      <p className="mt-6 text-center text-sm text-slate-600">
        Ingat kata sandi?{" "}
        <Link to="/masuk" className="font-semibold text-brand hover:underline">
          Masuk
        </Link>
      </p>
    </AuthShell>
  );
}
