import { useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useCallback, useContext, useEffect, type ReactNode } from "react";
import { api } from "./api/client";
import type { Me } from "./api/types";

// Who is logged in. Read once on opening and again when the hub answered 401 (the session ended
// or the user was disabled); then the app shows the login page. Logout and someone else's
// 401 reset the cache of the other queries: the next user will not see the previous one's data.

const ME_KEY = ["auth", "me"];

/** Exactly the "who am I" key: the rest under "auth" (API tokens) is user data, which logout drops. */
const isMeKey = (key: readonly unknown[]) => key.length === ME_KEY.length && key.every((k, i) => k === ME_KEY[i]);

interface Auth {
  me?: Me;
  error?: Error;
  loading: boolean;
  refresh: () => Promise<void>;
  /** Admin: settings, users, the turn journal and logs. */
  isAdmin: boolean;
  /** A real user is logged in (not "login off"). */
  signedIn: boolean;
  logout: () => Promise<void>;
}

const AuthCtx = createContext<Auth | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ME_KEY, queryFn: ({ signal }) => api.me(signal), staleTime: Infinity });
  const { refetch } = q;
  const refresh = useCallback(async () => {
    await refetch();
  }, [refetch]);
  const reset = useCallback(async () => {
    qc.removeQueries({ predicate: (x) => !isMeKey(x.queryKey) });
    await refetch();
  }, [qc, refetch]);
  useEffect(() => {
    api.onUnauthorized = () => void reset();
    return () => {
      api.onUnauthorized = undefined;
    };
  }, [reset]);
  const logout = useCallback(async () => {
    try {
      await api.logout();
    } finally {
      await reset();
    }
  }, [reset]);
  const me = q.data;
  const value: Auth = {
    me, error: q.error ?? undefined, loading: q.isPending, refresh, logout,
    isAdmin: me?.role === "admin",
    signedIn: Boolean(me?.user),
  };
  return <AuthCtx.Provider value={value}>{children}</AuthCtx.Provider>;
}

export function useAuth(): Auth {
  const v = useContext(AuthCtx);
  if (!v) throw new Error("useAuth outside AuthProvider");
  return v;
}

/** Login needed: login is required and there is no user. */
export function needsLogin(me?: Me): boolean {
  return me !== undefined && me.auth === "required" && !me.user;
}

/** Login only through the provider: with OIDC the hub accepts neither a password nor the setup token (except the break-glass
 *  CHESHIRE_PASSWORD_LOGIN), and the login page is one button. */
export function providerOnly(me?: Me): boolean {
  return Boolean(me?.oidc) && me?.password_login === false;
}
