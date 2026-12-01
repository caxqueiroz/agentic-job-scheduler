import { useQueryClient } from "@tanstack/react-query";
import type { Interceptor, Transport } from "@connectrpc/connect";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { bearer, errorMessage, makeClients, tokenStore } from "./api";
import { SessionContext, type Session } from "./useSession";

type Props = {
  makeTransport: (interceptor: Interceptor) => Transport;
  children: (state: { ready: boolean; session: Session | null }) => ReactNode;
};

// SessionProvider holds the API token and the caller's namespace. A stored
// token is checked with WhoAmI on load; a rejected token signs the user out.
export function SessionProvider({ makeTransport, children }: Props) {
  const [session, setSession] = useState<Session | null>(null);
  const [epoch, setEpoch] = useState(0);
  const queryClient = useQueryClient();
  const [ready, setReady] = useState(() => tokenStore.get() === null);
  const signOutRef = useRef<() => void>(() => {});

  const clients = useMemo(
    () => makeClients(makeTransport(bearer(tokenStore.get, () => signOutRef.current()))),
    [makeTransport],
  );

  const signOut = useCallback(() => {
    tokenStore.clear();
    // Drop every cached and in-flight query, so the next sign-in cannot reuse
    // an answer fetched with this token.
    void queryClient.cancelQueries();
    queryClient.clear();
    setSession(null);
    setReady(true);
  }, [queryClient]);
  useEffect(() => {
    signOutRef.current = signOut;
  }, [signOut]);

  const whoAmI = useCallback(async () => {
    const res = await clients.auth.whoAmI({});
    void queryClient.cancelQueries();
    queryClient.clear();
    setEpoch((n) => n + 1);
    setSession({ namespace: res.namespace, tokenId: res.tokenId, tokenName: res.tokenName, scopes: res.scopes });
  }, [clients, queryClient]);

  useEffect(() => {
    if (tokenStore.get() === null) {
      return;
    }
    whoAmI()
      .catch(() => tokenStore.clear())
      .finally(() => setReady(true));
  }, [whoAmI]);

  const signIn = useCallback(
    async (token: string): Promise<string | null> => {
      tokenStore.set(token);
      try {
        await whoAmI();
        return null;
      } catch (err) {
        tokenStore.clear();
        return errorMessage(err);
      }
    },
    [whoAmI],
  );

  const value = useMemo(() => ({ clients, session, epoch, signIn, signOut }), [clients, session, epoch, signIn, signOut]);
  return <SessionContext.Provider value={value}>{children({ ready, session })}</SessionContext.Provider>;
}
