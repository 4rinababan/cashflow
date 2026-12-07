import { useState, type FormEvent } from "react";
import { Link, Navigate } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { authApi } from "../api/auth";
import type { SignupStarted } from "../api/schemas";
import { Button, ErrorBox, Field, PasswordField } from "../components/ui";
import { ValidationError } from "../lib/errors";
import { normalizePhone } from "../lib/phone";
import { useSession } from "../session/session";
import AuthShell from "./AuthShell";
import { useWhatsAppPoll, WhatsAppCodePanel } from "./WhatsAppVerify";

export default function Register() {
  const { status } = useSession();
  const [form, setForm] = useState({ phone: "", displayName: "", email: "", password: "" });
  const [signup, setSignup] = useState<SignupStarted | null>(null);
  const pollError = useWhatsAppPoll(signup, authApi.completeSignup, () => setSignup(null));

  const start = useMutation({
    mutationFn: () => {
      const displayName = form.displayName.trim();
      if (displayName.length < 1 || displayName.length > 100) throw new ValidationError("Nama 1-100 karakter.");
      const email = form.email.trim();
      if (email && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) throw new ValidationError("Email tidak valid.");
      if (form.password.length < 8) throw new ValidationError("Kata sandi minimal 8 karakter.");
      return authApi.startSignup({ phone: normalizePhone(form.phone), displayName, email, password: form.password });
    },
    onSuccess: (started) => {
      setForm((f) => ({ ...f, password: "" }));
      setSignup(started);
    },
  });

  // A signup that just completed lands on the dashboard with the passkey offer.
  if (status === "signedIn") return <Navigate to={signup ? "/app?baru=1" : "/app"} replace />;

  if (signup) {
    return (
      <AuthShell title="Verifikasi nomor HP" subtitle="Kirim pesan berikut ke WhatsApp Catetin dari nomor yang Anda daftarkan.">
        <WhatsAppCodePanel message={`DAFTAR ${signup.code}`} waLink={signup.waLink} pollError={pollError} onBack={() => setSignup(null)} />
      </AuthShell>
    );
  }

  const set = (key: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [key]: e.target.value }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    start.mutate();
  };

  return (
    <AuthShell title="Daftar akun" subtitle="Nomor HP Anda diverifikasi lewat satu pesan WhatsApp.">
      <form onSubmit={submit} className="space-y-4" noValidate>
        <Field label="Nomor HP (WhatsApp)" value={form.phone} onChange={set("phone")} placeholder="0812 3456 7890" inputMode="tel" autoComplete="tel" maxLength={20} required />
        <Field label="Nama" value={form.displayName} onChange={set("displayName")} placeholder="Nama Anda" autoComplete="name" maxLength={100} required />
        <Field label="Email (opsional)" type="email" value={form.email} onChange={set("email")} placeholder="nama@email.com" autoComplete="email" maxLength={254} />
        <PasswordField label="Kata sandi" value={form.password} onChange={set("password")} autoComplete="new-password" hint="Minimal 8 karakter." required />
        <ErrorBox error={start.error ?? pollError} />
        <Button type="submit" className="w-full" busy={start.isPending}>
          Lanjut verifikasi WhatsApp
        </Button>
      </form>
      <p className="mt-6 text-center text-sm text-slate-600">
        Sudah punya akun?{" "}
        <Link to="/masuk" className="font-semibold text-brand hover:underline">
          Masuk
        </Link>
      </p>
    </AuthShell>
  );
}
