import { z } from "zod";

// Wire shapes of the Go backend. Every response is parsed here, at the
// boundary: the rest of the app only sees these typed values.

export const userSchema = z.object({
  id: z.string(),
  phone: z.string().default(""),
  email: z.string().default(""),
  displayName: z.string(),
});
export type User = z.infer<typeof userSchema>;

export const authResultSchema = z.object({
  user: userSchema,
  accessToken: z.string().min(1),
});
export type AuthResult = z.infer<typeof authResultSchema>;

export const signupStartedSchema = z.object({
  signupId: z.string(),
  secret: z.string(),
  code: z.string(),
  waLink: z.string(),
  expiresAt: z.string(),
});
export type SignupStarted = z.infer<typeof signupStartedSchema>;

export const resetStartedSchema = z.object({
  resetId: z.string(),
  secret: z.string(),
  code: z.string(),
  waLink: z.string(),
  expiresAt: z.string(),
});
export type ResetStarted = z.infer<typeof resetStartedSchema>;

export const roleSchema = z.enum(["owner", "member"]);

export const workspaceSchema = z.object({
  id: z.string(),
  name: z.string(),
  createdAt: z.string(),
  role: roleSchema.optional(),
});
export type Workspace = z.infer<typeof workspaceSchema>;

export const memberSchema = z.object({
  userId: z.string(),
  phone: z.string().default(""),
  email: z.string().optional(),
  displayName: z.string(),
  role: roleSchema,
  createdAt: z.string(),
});
export type Member = z.infer<typeof memberSchema>;

export const inviteSchema = z.object({
  id: z.string(),
  workspaceId: z.string(),
  workspaceName: z.string().optional(),
  phone: z.string(),
  expiresAt: z.string(),
  createdAt: z.string(),
});
export type Invite = z.infer<typeof inviteSchema>;

export const directionSchema = z.enum(["income", "expense"]);
export type Direction = z.infer<typeof directionSchema>;

export const accountSchema = z.object({
  id: z.string(),
  name: z.string(),
  currency: z.string(),
  archived: z.boolean(),
  balanceMinor: z.number().int(),
  createdAt: z.string(),
});
export type Account = z.infer<typeof accountSchema>;

export const categorySchema = z.object({
  id: z.string(),
  name: z.string(),
  kind: directionSchema,
  archived: z.boolean(),
  createdAt: z.string(),
});
export type Category = z.infer<typeof categorySchema>;

export const transactionSchema = z.object({
  id: z.string(),
  accountId: z.string(),
  categoryId: z.string(),
  direction: directionSchema,
  amountMinor: z.number().int(),
  currency: z.string(),
  occurredAt: z.string(),
  note: z.string(),
  createdByUserId: z.string().nullish(),
});
export type Transaction = z.infer<typeof transactionSchema>;

export const transactionPageSchema = z.object({
  items: z.array(transactionSchema).nullable().transform((v) => v ?? []),
  total: z.number().int(),
  limit: z.number().int(),
  offset: z.number().int(),
});
export type TransactionPage = z.infer<typeof transactionPageSchema>;

export const summarySchema = z.object({
  from: z.string(),
  to: z.string(),
  incomeMinor: z.number().int(),
  expenseMinor: z.number().int(),
  netMinor: z.number().int(),
  transactionCount: z.number().int(),
});
export type Summary = z.infer<typeof summarySchema>;

export const categoryBreakdownSchema = z.object({
  categoryId: z.string(),
  categoryName: z.string(),
  kind: directionSchema,
  totalMinor: z.number().int(),
  transactionCount: z.number().int(),
});
export type CategoryBreakdown = z.infer<typeof categoryBreakdownSchema>;

export const trendPointSchema = z.object({
  month: z.string(),
  incomeMinor: z.number().int(),
  expenseMinor: z.number().int(),
  netMinor: z.number().int(),
});
export type TrendPoint = z.infer<typeof trendPointSchema>;

export const passkeySchema = z.object({
  id: z.string(),
  name: z.string(),
  createdAt: z.string(),
  lastUsedAt: z.string().optional(),
});
export type Passkey = z.infer<typeof passkeySchema>;

/** A begun WebAuthn ceremony; publicKey goes to the browser as-is. */
export const challengeSchema = z.object({
  ceremonyId: z.string(),
  publicKey: z.record(z.string(), z.unknown()),
});
export type Challenge = z.infer<typeof challengeSchema>;

/** A broadcast from the Catetin team, as one user sees it. */
export const notificationSchema = z.object({
  id: z.string(),
  title: z.string(),
  body: z.string(),
  imageUrl: z.string().nullable(),
  ctaLabel: z.string().nullable(),
  ctaUrl: z.string().nullable(),
  sentAt: z.string(),
  read: z.boolean(),
});
export type Notification = z.infer<typeof notificationSchema>;

/** What AI receipt scanning read from a photo; a suggestion, never saved by itself. */
export const receiptDraftSchema = z.object({
  merchant: z.string(),
  occurredAt: z
    .string()
    .regex(/^\d{4}-\d{2}-\d{2}$/)
    .nullable(),
  currency: z.string(),
  totalMinor: z.number().int().nonnegative(),
  categoryGuess: z.string(),
  lineItems: z.array(z.object({ description: z.string(), amountMinor: z.number().int() })),
  confidence: z.number(),
  receiptPhotoId: z.string().optional(),
});
export type ReceiptDraft = z.infer<typeof receiptDraftSchema>;
