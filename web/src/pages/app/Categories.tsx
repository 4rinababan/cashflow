import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import type { Category, Direction } from "../../api/schemas";
import { Button, Card, Empty, ErrorBox, Loading, Modal, PageHeader } from "../../components/ui";
import { useWorkspaceId } from "../../session/workspace";
import NameForm, { validName } from "./NameForm";
import { keys, useCategories } from "./queries";

type Editing = { kind: Direction; category?: Category } | null;

export default function Categories() {
  const w = useWorkspaceId();
  const queryClient = useQueryClient();
  const categories = useCategories();
  const [editing, setEditing] = useState<Editing>(null);

  const invalidate = () => queryClient.invalidateQueries({ queryKey: keys.categories(w) });
  const save = useMutation({
    mutationFn: (name: string) =>
      editing?.category
        ? ledgerApi.updateCategory(w, editing.category.id, { name: validName(name) })
        : ledgerApi.createCategory(w, validName(name), editing?.kind ?? "expense"),
    onSuccess: async () => {
      await invalidate();
      setEditing(null);
    },
  });
  const archive = useMutation({
    mutationFn: (c: Category) => ledgerApi.updateCategory(w, c.id, { archived: !c.archived }),
    onSuccess: invalidate,
  });

  const open = (e: Editing) => {
    save.reset();
    setEditing(e);
  };

  const section = (kind: Direction, title: string) => {
    const items = (categories.data ?? []).filter((c) => c.kind === kind);
    return (
      <Card>
        <div className="mb-2 flex items-center justify-between">
          <h2 className="font-semibold text-navy">{title}</h2>
          <Button variant="ghost" onClick={() => open({ kind })}>
            + Tambah
          </Button>
        </div>
        {items.length === 0 ? (
          <Empty title="Belum ada kategori" />
        ) : (
          <ul className="divide-y divide-slate-100">
            {items.map((c) => (
              <li key={c.id} className={`flex items-center gap-2 py-2 ${c.archived ? "opacity-60" : ""}`}>
                <span className="flex-1 text-slate-800">
                  {c.name} {c.archived && <span className="ml-1 rounded bg-slate-100 px-1.5 py-0.5 text-xs text-slate-500">diarsipkan</span>}
                </span>
                <Button variant="ghost" onClick={() => open({ kind, category: c })}>
                  Ubah
                </Button>
                <Button variant="ghost" busy={archive.isPending && archive.variables?.id === c.id} onClick={() => archive.mutate(c)}>
                  {c.archived ? "Pulihkan" : "Arsipkan"}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </Card>
    );
  };

  return (
    <>
      <PageHeader title="Kategori" back="/app/profil" />
      {categories.isLoading ? (
        <Loading />
      ) : categories.error ? (
        <ErrorBox error={categories.error} onRetry={() => void categories.refetch()} />
      ) : (
        <div className="grid gap-6 lg:grid-cols-2">
          {section("expense", "Pengeluaran")}
          {section("income", "Pemasukan")}
        </div>
      )}
      <div className="mt-3">
        <ErrorBox error={archive.error} />
      </div>
      <Modal open={editing !== null} title={editing?.category ? "Ubah kategori" : "Kategori baru"} onClose={() => setEditing(null)}>
        <NameForm
          key={editing?.category?.id ?? editing?.kind ?? "none"}
          initial={editing?.category?.name ?? ""}
          onSave={(name) => save.mutate(name)}
          busy={save.isPending}
          error={save.error}
          onCancel={() => setEditing(null)}
        />
      </Modal>
    </>
  );
}
