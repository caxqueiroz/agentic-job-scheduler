import { createContext, useContext } from "react";

import type { Clients } from "./api";
import type { Scope } from "./gen/ajs/v1/token_pb";

export type Session = {
  namespace: string;
  // The id of the API token in use; names are not unique, ids are.
  tokenId: string;
  // The name of the API token in use.
  tokenName: string;
  scopes: Scope[];
};

export type SessionState = {
  clients: Clients;
  session: Session | null;
  // epoch counts sign-ins, so two sessions in one namespace differ.
  epoch: number;
  signIn: (token: string) => Promise<string | null>;
  signOut: () => void;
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
