import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from "react";

// A crumb is an optional small label ("Job") over a value (the job's name). Without
// to, the value is plain text, as for the current page.
export type Crumb = { label?: string; value: string; to?: string };

type Chrome = { crumbs: Crumb[]; actions: ReactNode };
type Setters = { setCrumbs: (c: Crumb[]) => void; setActions: (a: ReactNode) => void };

const none: Crumb[] = [];
const StateContext = createContext<Chrome>({ crumbs: none, actions: null });
// The setters are their own context, so a page calling the hook does not
// re-render each time it sets the chrome. A null value means no provider.
const SetterContext = createContext<Setters | null>(null);

// PageChromeProvider holds what the top bar shows for the current page.
export function PageChromeProvider({ children }: { children: ReactNode }) {
  const [crumbs, setCrumbs] = useState<Crumb[]>(none);
  const [actions, setActions] = useState<ReactNode>(null);
  const setters = useMemo(() => ({ setCrumbs, setActions }), []);
  const state = useMemo(() => ({ crumbs, actions }), [crumbs, actions]);
  return (
    <SetterContext.Provider value={setters}>
      <StateContext.Provider value={state}>{children}</StateContext.Provider>
    </SetterContext.Provider>
  );
}

// usePageChromeState is read by the top bar.
// eslint-disable-next-line react-refresh/only-export-components
export function usePageChromeState(): Chrome {
  return useContext(StateContext);
}

// usePageChrome sets the crumbs and the primary action of the top bar while
// the calling page is mounted. A field left out is not touched, so a page and
// a component inside it can each set one. Outside a provider it does nothing.
// eslint-disable-next-line react-refresh/only-export-components
export function usePageChrome({ crumbs, actions }: { crumbs?: Crumb[]; actions?: ReactNode }): void {
  const setters = useContext(SetterContext);
  const key = crumbs ? JSON.stringify(crumbs) : null;
  useEffect(() => {
    if (!setters || key === null) {
      return;
    }
    setters.setCrumbs(JSON.parse(key) as Crumb[]);
    return () => setters.setCrumbs(none);
  }, [setters, key]);
  // actions is a new element on every render, so this runs on each one; it
  // only sets state in the provider, which does not re-render the page.
  useEffect(() => {
    if (!setters || actions === undefined) {
      return;
    }
    setters.setActions(actions);
  });
  const has = actions !== undefined;
  useEffect(() => {
    if (!setters || !has) {
      return;
    }
    return () => setters.setActions(null);
  }, [setters, has]);
}
