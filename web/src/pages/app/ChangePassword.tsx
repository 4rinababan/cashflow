import { useState, type FormEvent } from "react";
import { useMutation } from "@tanstack/react-query";
import { authApi } from "../../api/auth";
import { ApiError } from "../../api/http";
import { Button, Card, ErrorBox, PasswordField } from "../../components/ui";
import { ValidationError } from "../../lib/errors";

const empty = { current: "", next: "", confirm: "" };

/** Profile card: change the password; every other device is signed out. */
export function ChangePassword() {
  const [form, setForm] = useState(empty);
  const change = useMutation({
    mutationFn: async () => {
      if (!form.current) throw new ValidationError("Kata sandi saat ini wajib diisi.");
      if (form.next.length < 8) throw new ValidationError("Kata sandi baru minimal 8 karakter.");
      if (form.next !== form.confirm) throw new ValidationError("Konfirmasi kata sandi tidak sama.");
      try {
        return await authApi.changePassword(form.current, form.next);
      } catch (err) {
        if (err instanceof ApiError && err.status === 403) throw new ValidationError("Kata sandi saat ini salah.");
        throw err;
      }
    },
    onSuccess: () => setForm(empty),
  });

  const set = (key: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) => {
    change.reset();
    setForm((f) => ({ ...f, [key]: e.target.value }));
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    change.mutate();
  };

  return (
    <Card className="mt-6">
      <h2 className="font-semibold text-navy">Ganti kata sandi</h2>
      <p className="mb-4 text-sm text-slate-500">Perangkat lain yang masuk ke akun ini akan keluar otomatis.</p>
      <form onSubmit={submit} className="space-y-4" noValidate>
        <PasswordField label="Kata sandi saat ini" value={form.current} onChange={set("current")} autoComplete="current-password" required />
        <PasswordField label="Kata sandi baru" value={form.next} onChange={set("next")} autoComplete="new-password" hint="Minimal 8 karakter." required />
        <PasswordField label="Ulangi kata sandi baru" value={form.confirm} onChange={set("confirm")} autoComplete="new-password" required />
        <ErrorBox error={change.error} />
        {change.isSuccess && (
          <p className="rounded-xl bg-emerald-50 px-3.5 py-2.5 text-sm text-emerald-700" role="status">
            Kata sandi berhasil diganti.
          </p>
        )}
        <Button type="submit" busy={change.isPending}>
          Simpan kata sandi
        </Button>
      </form>
    </Card>
  );
}
