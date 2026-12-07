import { z } from "zod";
import { request, seg } from "./http";
import {
  accountSchema,
  categorySchema,
  transactionPageSchema,
  transactionSchema,
  type Account,
  type Category,
  type Direction,
  type Transaction,
  type TransactionPage,
} from "./schemas";

const ws = (workspaceId: string) => `/workspaces/${seg(workspaceId)}`;

export interface TransactionQuery {
  accountId?: string;
  categoryId?: string;
  direction?: Direction;
  from?: string; // YYYY-MM-DD
  to?: string;
  limit: number;
  offset: number;
}

export interface TransactionInput {
  accountId: string;
  categoryId: string;
  direction: Direction;
  amountMinor: number;
  occurredAt: string; // YYYY-MM-DD
  note: string;
}

export const ledgerApi = {
  accounts: (w: string): Promise<Account[]> => request("GET", `${ws(w)}/accounts`, { schema: z.array(accountSchema) }),
  createAccount: (w: string, name: string, currency: string): Promise<Account> =>
    request("POST", `${ws(w)}/accounts`, { body: { name, currency }, schema: accountSchema }),
  updateAccount: (w: string, id: string, patch: { name?: string; archived?: boolean }): Promise<Account> =>
    request("PATCH", `${ws(w)}/accounts/${seg(id)}`, { body: patch, schema: accountSchema }),

  categories: (w: string): Promise<Category[]> => request("GET", `${ws(w)}/categories`, { schema: z.array(categorySchema) }),
  createCategory: (w: string, name: string, kind: Direction): Promise<Category> =>
    request("POST", `${ws(w)}/categories`, { body: { name, kind }, schema: categorySchema }),
  updateCategory: (w: string, id: string, patch: { name?: string; archived?: boolean }): Promise<Category> =>
    request("PATCH", `${ws(w)}/categories/${seg(id)}`, { body: patch, schema: categorySchema }),

  transactions(w: string, q: TransactionQuery): Promise<TransactionPage> {
    const params = new URLSearchParams({ limit: String(q.limit), offset: String(q.offset) });
    if (q.accountId) params.set("accountId", q.accountId);
    if (q.categoryId) params.set("categoryId", q.categoryId);
    if (q.direction) params.set("direction", q.direction);
    if (q.from) params.set("from", q.from);
    if (q.to) params.set("to", q.to);
    return request("GET", `${ws(w)}/transactions?${params}`, { schema: transactionPageSchema });
  },
  /** receiptPhotoId attaches the photo of a scanned receipt (from receiptsApi.scan). */
  createTransaction: (w: string, input: TransactionInput & { receiptPhotoId?: string }): Promise<Transaction> =>
    request("POST", `${ws(w)}/transactions`, { body: { ...input, currency: "IDR" }, schema: transactionSchema }),
  updateTransaction: (w: string, id: string, input: TransactionInput): Promise<Transaction> =>
    request("PATCH", `${ws(w)}/transactions/${seg(id)}`, { body: input, schema: transactionSchema }),
  deleteTransaction: (w: string, id: string): Promise<void> => request("DELETE", `${ws(w)}/transactions/${seg(id)}`),
};
