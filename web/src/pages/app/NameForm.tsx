import { useState, type FormEvent } from "react";
import { Button, ErrorBox, Field } from "../../components/ui";
import { ValidationError } from "../../lib/errors";

export default function NameForm({ initial, onSave, busy, error, onCancel }: { initial: string; onSave: (name: string) => void; busy: boolean; error: unknown; onCancel: () => void }) {
  const [name, setName] = useState(initial);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    onSave(name);
  };
  return (
    <form onSubmit={submit} className="space-y-4" noValidate>
      <Field label="Nama" value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoFocus required />
      <ErrorBox error={error} />
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={onCancel}>
          Batal
        </Button>
        <Button type="submit" busy={busy}>
          Simpan
        </Button>
      </div>
    </form>
  );
}

export function validName(name: string): string {
  const trimmed = name.trim();
  if (trimmed.length < 1 || trimmed.length > 100) throw new ValidationError("Nama 1-100 karakter.");
  return trimmed;
}

