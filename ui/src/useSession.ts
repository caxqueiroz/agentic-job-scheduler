import { createContext, useContext } from "react";

import type { Clients } from "./api";
import type { AuthMethod } from "./gen/ajs/v1/auth_pb";
import type { Scope } from "./gen/ajs/v1/token_pb";

export type Session = {
  namespace: string;
  // The id of the API token in use (empty for SSO sessions).
  tokenId: string;
  // The name of the API token in use (empty for SSO sessions).
  tokenName: string;
  scopes: Scope[];
  authMethod: AuthMethod;
  userId: string;
  displayName: string;
  availableNamespaces: string[];
};

export type SessionState = {
  clients: Clients;
  session: Session | null;
  // epoch counts sign-ins and namespace switches, so two sessions differ.
  epoch: number;
  signIn: (token: string) => Promise<string | null>;
  signOut: () => void;
  switchNamespace: (namespace: string) => Promise<string | null>;
};

export const SessionContext = createContext<SessionState | null>(null);

export function useSession(): SessionState {
  const s = useContext(SessionContext);
  if (!s) {
    throw new Error("useSession outside SessionProvider");
  }
  return s;
}

export function useClients(): Clients {
  return useSession().clients;
}
