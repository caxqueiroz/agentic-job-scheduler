import { useQueryClient } from "@tanstack/react-query";
import type { Interceptor, Transport } from "@connectrpc/connect";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { bearer, errorMessage, logoutSSO, makeClients, tokenStore } from "./api";
import { AuthMethod } from "./gen/ajs/v1/auth_pb";
import { SessionContext, type Session } from "./useSession";

type Props = {
  makeTransport: (interceptor: Interceptor) => Transport;
  children: (state: { ready: boolean; session: Session | null }) => ReactNode;
};

// SessionProvider holds either an API token or an HttpOnly SSO session. On
// mount it always probes WhoAmI so an active SSO cookie session is picked up
// automatically; a rejected credential returns the user to sign-in.
export function SessionProvider({ makeTransport, children }: Props) {
  const [session, setSession] = useState<Session | null>(null);
  const [epoch, setEpoch] = useState(0);
  const queryClient = useQueryClient();
  const [ready, setReady] = useState(false);
  const signOutRef = useRef<() => void>(() => {});
  const authMethodRef = useRef<AuthMethod>(AuthMethod.UNSPECIFIED);

  const clients = useMemo(
    () => makeClients(makeTransport(bearer(tokenStore.get, () => signOutRef.current()))),
    [makeTransport],
  );

  const signOut = useCallback(() => {
    const wasSSO = authMethodRef.current === AuthMethod.SSO;
    authMethodRef.current = AuthMethod.UNSPECIFIED;
    tokenStore.clear();
    if (wasSSO) {
      void logoutSSO();
    }
    // Drop every cached and in-flight query, so the next sign-in cannot reuse
    // an answer fetched with this session.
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
    const method = res.authMethod === AuthMethod.UNSPECIFIED ? AuthMethod.TOKEN : res.authMethod;
    authMethodRef.current = method;
    setEpoch((n) => n + 1);
    setSession({
      namespace: res.namespace,
      tokenId: res.tokenId,
      tokenName: res.tokenName,
      scopes: res.scopes,
      authMethod: method,
      userId: res.userId,
      displayName: res.displayName,
      availableNamespaces: res.availableNamespaces.length > 0 ? res.availableNamespaces : res.namespace ? [res.namespace] : [],
    });
  }, [clients, queryClient]);

  useEffect(() => {
    whoAmI()
      .catch(() => {
        tokenStore.clear();
        setSession(null);
      })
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

  const switchNamespace = useCallback(
    async (namespace: string): Promise<string | null> => {
      try {
        const res = await clients.auth.switchNamespace({ namespace });
        void queryClient.cancelQueries();
        queryClient.clear();
        setEpoch((n) => n + 1);
        setSession((prev) =>
          prev
            ? {
                ...prev,
                namespace: res.namespace,
                scopes: res.scopes,
              }
            : prev,
        );
        return null;
      } catch (err) {
        return errorMessage(err);
      }
    },
    [clients, queryClient],
  );

  const value = useMemo(
    () => ({ clients, session, epoch, signIn, signOut, switchNamespace }),
    [clients, session, epoch, signIn, signOut, switchNamespace],
  );
  return <SessionContext.Provider value={value}>{children({ ready, session })}</SessionContext.Provider>;
}
