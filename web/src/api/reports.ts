import { z } from "zod";
import { request, seg } from "./http";
import { categoryBreakdownSchema, summarySchema, trendPointSchema, type CategoryBreakdown, type Summary, type TrendPoint } from "./schemas";

const ws = (workspaceId: string) => `/workspaces/${seg(workspaceId)}/reports`;

export const reportsApi = {
  summary: (w: string, from: string, to: string): Promise<Summary> =>
    request("GET", `${ws(w)}/summary?${new URLSearchParams({ from, to })}`, { schema: summarySchema }),
  byCategory: async (w: string, from: string, to: string): Promise<CategoryBreakdown[]> =>
    (
      await request("GET", `${ws(w)}/by-category?${new URLSearchParams({ from, to })}`, {
        schema: z.object({ categories: z.array(categoryBreakdownSchema).nullable() }),
      })
    ).categories ?? [],
  monthlyTrend: (w: string, months: number): Promise<TrendPoint[]> =>
    request("GET", `${ws(w)}/monthly-trend?months=${months}`, { schema: z.array(trendPointSchema).nullable().transform((v) => v ?? []) }),
};
