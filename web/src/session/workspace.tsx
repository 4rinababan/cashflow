import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { workspacesApi } from "../api/workspaces";
import type { Workspace } from "../api/schemas";
import { useSession } from "./session";

const STORAGE_KEY = "catetin.workspaceId"; // an id, not a secret

interface WorkspaceValue {
  workspaces: Workspace[];
  current: Workspace | null;
  select: (id: string) => void;
  isLoading: boolean;
  error: unknown;
  refetch: () => void;
}

const WorkspaceContext = createContext<WorkspaceValue | null>(null);

export const workspacesKey = ["workspaces"] as const;

/** The signed-in user's workspaces and which one the app is showing. */
export function WorkspaceProvider({ children }: { children: ReactNode }) {
  const { user } = useSession();
  const query = useQuery({ queryKey: [...workspacesKey, user?.id], queryFn: workspacesApi.list, enabled: !!user });
  const [selectedId, setSelectedId] = useState<string | null>(() => localStorage.getItem(STORAGE_KEY));

  const workspaces = useMemo(() => query.data ?? [], [query.data]);
  const current = workspaces.find((w) => w.id === selectedId) ?? workspaces[0] ?? null;

  const select = useCallback((id: string) => {
    localStorage.setItem(STORAGE_KEY, id);
    setSelectedId(id);
  }, []);

  const value = useMemo(
    () => ({ workspaces, current, select, isLoading: query.isLoading, error: query.error, refetch: () => void query.refetch() }),
    [workspaces, current, select, query],
  );
  return <WorkspaceContext.Provider value={value}>{children}</WorkspaceContext.Provider>;
}

export function useWorkspace(): WorkspaceValue {
  const value = useContext(WorkspaceContext);
  if (!value) throw new Error("useWorkspace outside WorkspaceProvider");
  return value;
}

/** The current workspace id; only rendered inside a layout that waits for one. */
export function useWorkspaceId(): string {
  const { current } = useWorkspace();
  if (!current) throw new Error("No workspace selected");
  return current.id;
}
