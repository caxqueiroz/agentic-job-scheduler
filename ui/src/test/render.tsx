import { QueryClient } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import type { ReactElement } from "react";

import { Providers } from "../providers";

type Options = { initialEntries?: string[]; queryClient?: QueryClient };

// renderApp renders ui inside Providers with a memory router and a fresh
// QueryClient with retries off.
export function renderApp(ui: ReactElement, opts: Options = {}) {
  const queryClient =
    opts.queryClient ?? new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <Providers router="memory" initialEntries={opts.initialEntries ?? ["/"]} queryClient={queryClient}>
      {ui}
    </Providers>,
  );
}
