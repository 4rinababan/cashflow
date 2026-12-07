import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { onSessionChange, refreshSession } from "../api/http";
import type { User } from "../api/schemas";

type Status = "loading" | "signedOut" | "signedIn";

interface SessionValue {
  status: Status;
  user: User | null;
  /** Replaces the cached user after a profile change. */
  setUser: (user: User) => void;
}

const SessionContext = createContext<SessionValue | null>(null);

/**
 * Owns "who is signed in". On load it trades the refresh cookie for a
 * session; every later sign-in, refresh or sign-out arrives through
 * onSessionChange. Signing out drops every cached query, so the next user
 * never sees the previous one's data.
 */
export function SessionProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const [status, setStatus] = useState<Status>("loading");
  const [user, setUserState] = useState<User | null>(null);

  useEffect(() => {
    const off = onSessionChange((result) => {
      if (result) {
        setUserState(result.user);
        setStatus("signedIn");
      } else {
        setUserState(null);
        setStatus("signedOut");
        queryClient.clear();
      }
    });
    refreshSession().catch(() => setStatus("signedOut"));
    return off;
  }, [queryClient]);

  const setUser = useCallback((u: User) => setUserState(u), []);
  const value = useMemo(() => ({ status, user, setUser }), [status, user, setUser]);
  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

export function useSession(): SessionValue {
  const value = useContext(SessionContext);
  if (!value) throw new Error("useSession outside SessionProvider");
  return value;
}
