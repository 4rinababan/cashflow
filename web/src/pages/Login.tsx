import { useState, type FormEvent } from "react";
import { Link, Navigate, useNavigate } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { authApi } from "../api/auth";
import { ApiError } from "../api/http";
import { passkeysApi } from "../api/passkeys";
import { Button, ErrorBox, Field, PasswordField } from "../components/ui";
import { ValidationError } from "../lib/errors";
import { normalizePhone } from "../lib/phone";
import { passkeysSupported } from "../lib/webauthn";
import { useSession } from "../session/session";
import AuthShell from "./AuthShell";

function normalizeIdentifier(raw: string): string {
  const value = raw.trim();
  if (value.includes("@")) {
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value)) throw new ValidationError("Email tidak valid.");
    return value;
  }
  return normalizePhone(value);
}

export default function Login() {
  const { status } = useSession();
  const navigate = useNavigate();
  const [identifier, setIdentifier] = useState("");
  const [password, setPassword] = useState("");

  const login = useMutation({
    mutationFn: async () => {
      if (!password) throw new ValidationError("Kata sandi wajib diisi.");
      try {
        return await authApi.login(normalizeIdentifier(identifier), password);
      } catch (err) {
        // On this endpoint 401 means wrong credentials, not an expired session.
        if (err instanceof ApiError && err.status === 401) throw new ValidationError("Nomor HP/email atau kata sandi salah.");
        throw err;
      }
    },
    onSuccess: () => navigate("/app", { replace: true }),
  });
  const passkey = useMutation({
    mutationFn: passkeysApi.signIn,
    onSuccess: (result) => {
      if (result) navigate("/app", { replace: true });
    },
  });

  if (status === "signedIn") return <Navigate to="/app" replace />;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    passkey.reset();
    login.mutate();
  };

  return (
    <AuthShell title="Masuk" subtitle="Kelola keuangan Anda di Catetin.">
      <form onSubmit={submit} className="space-y-4" noValidate>
        <Field
          label="Nomor HP atau email"
          value={identifier}
          onChange={(e) => setIdentifier(e.target.value)}
          placeholder="0812 3456 7890"
          autoComplete="username webauthn"
          inputMode="email"
          required
        />
        <PasswordField
          label="Kata sandi"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          autoComplete="current-password"
          required
        />
        <div className="-mt-2 text-right">
          <Link to="/lupa-password" className="text-sm font-semibold text-brand hover:underline">
            Lupa kata sandi?
          </Link>
        </div>
        <ErrorBox error={login.error ?? passkey.error} />
        <Button type="submit" className="w-full" busy={login.isPending}>
          Masuk
        </Button>
      </form>
      {passkeysSupported() && (
        <>
          <div className="my-5 flex items-center gap-3 text-xs text-slate-400">
            <span className="h-px flex-1 bg-slate-200" />
            atau
            <span className="h-px flex-1 bg-slate-200" />
          </div>
          <Button
            variant="secondary"
            className="w-full"
            busy={passkey.isPending}
            onClick={() => {
              login.reset();
              passkey.mutate();
            }}
          >
            🔐 Masuk dengan passkey
          </Button>
        </>
      )}
      <p className="mt-6 text-center text-sm text-slate-600">
        Belum punya akun?{" "}
        <Link to="/daftar" className="font-semibold text-brand hover:underline">
          Daftar
        </Link>
      </p>
    </AuthShell>
  );
}
