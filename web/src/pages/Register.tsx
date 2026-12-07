import { useEffect, useState, type FormEvent } from "react";
import { Link, Navigate } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { authApi } from "../api/auth";
import { ApiError, NetworkError } from "../api/http";
import type { SignupStarted } from "../api/schemas";
import { Button, ErrorBox, Field, Spinner } from "../components/ui";
import { ValidationError } from "../lib/errors";
import { normalizePhone } from "../lib/phone";
import { useSession } from "../session/session";
import AuthShell from "./AuthShell";

const POLL_MS = 3000;

/** Only a wa.me link is ever opened, whatever the server sent. */
function safeWaLink(link: string): string | null {
  try {
    const url = new URL(link);
    return url.protocol === "https:" && url.hostname === "wa.me" ? url.toString() : null;
  } catch {
    return null;
  }
}

export default function Register() {
  const { status } = useSession();
  const [form, setForm] = useState({ phone: "", displayName: "", email: "", password: "" });
  const [signup, setSignup] = useState<SignupStarted | null>(null);
  const [pollError, setPollError] = useState<unknown>(null);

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
      setPollError(null);
      setSignup(started);
    },
  });

  // Wait for the WhatsApp message: poll until the server has it, the signup
  // expires, or the user goes back to edit.
  useEffect(() => {
    if (!signup) return;
    let stopped = false;
    let timer: number | undefined;
    const tick = async () => {
      try {
        const result = await authApi.completeSignup(signup);
        if (stopped) return;
        if (result) return; // the session change redirects (see below)
      } catch (err) {
        if (stopped) return;
        if (err instanceof ApiError && err.status < 500 && err.status !== 429) {
          setSignup(null);
          setPollError(err);
          return;
        }
        if (!(err instanceof NetworkError) && !(err instanceof ApiError)) {
          setPollError(err);
        }
      }
      timer = window.setTimeout(tick, POLL_MS);
    };
    timer = window.setTimeout(tick, POLL_MS);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [signup]);

  // A signup that just completed lands on the dashboard with the passkey offer.
  if (status === "signedIn") return <Navigate to={signup ? "/app?baru=1" : "/app"} replace />;

  if (signup) {
    const message = `DAFTAR ${signup.code}`;
    const wa = safeWaLink(signup.waLink);
    return (
      <AuthShell title="Verifikasi nomor HP" subtitle="Kirim pesan berikut ke WhatsApp Catetin dari nomor yang Anda daftarkan.">
        <div className="space-y-5">
          <div className="rounded-2xl bg-slate-50 py-5 text-center">
            <p className="font-mono text-2xl font-bold tracking-wider text-navy">{message}</p>
            <button
              type="button"
              className="mt-2 text-xs font-semibold text-brand hover:underline"
              onClick={() => void navigator.clipboard?.writeText(message)}
            >
              Salin teks
            </button>
          </div>
          {wa ? (
            <a
              href={wa}
              target="_blank"
              rel="noopener noreferrer"
              className="flex w-full items-center justify-center rounded-xl bg-[#25D366] px-4 py-3 font-semibold text-white hover:brightness-95"
            >
              Buka WhatsApp
            </a>
          ) : (
            <p className="text-sm text-slate-600">Kirim pesan di atas ke WhatsApp Catetin secara manual.</p>
          )}
          <div className="flex items-center justify-center gap-2 text-sm text-slate-500" role="status">
            <Spinner className="h-4 w-4" /> Menunggu pesan Anda…
          </div>
          <ErrorBox error={pollError} />
          <Button variant="ghost" className="w-full" onClick={() => setSignup(null)}>
            Ubah data
          </Button>
        </div>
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
        <Field label="Kata sandi" type="password" value={form.password} onChange={set("password")} autoComplete="new-password" hint="Minimal 8 karakter." required />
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
