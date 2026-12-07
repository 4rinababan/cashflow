import { useQuery } from "@tanstack/react-query";
import { ledgerApi } from "../../api/ledger";
import { useWorkspaceId } from "../../session/workspace";

// Query keys start with the workspace id, so switching workspace never shows
// another workspace's cached rows.
export const keys = {
  accounts: (w: string) => ["ws", w, "accounts"] as const,
  categories: (w: string) => ["ws", w, "categories"] as const,
  transactions: (w: string) => ["ws", w, "transactions"] as const,
  reports: (w: string) => ["ws", w, "reports"] as const,
  members: (w: string) => ["ws", w, "members"] as const,
};

export function useAccounts() {
  const w = useWorkspaceId();
  return useQuery({ queryKey: keys.accounts(w), queryFn: () => ledgerApi.accounts(w) });
}

export function useCategories() {
  const w = useWorkspaceId();
  return useQuery({ queryKey: keys.categories(w), queryFn: () => ledgerApi.categories(w) });
}
