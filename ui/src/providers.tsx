import { ChakraProvider } from "@chakra-ui/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { BrowserRouter, MemoryRouter } from "react-router";

import { ColorModeProvider } from "./colorMode";
import { system } from "./theme";

type Props = {
  queryClient?: QueryClient;
  router?: "browser" | "memory";
  initialEntries?: string[];
  children: ReactNode;
};

export function Providers({ queryClient, router = "browser", initialEntries, children }: Props) {
  const [defaultClient] = useState(() => new QueryClient());
  const Router = router === "memory" ? MemoryRouter : BrowserRouter;
  const routerProps = router === "memory" ? { initialEntries } : {};
  return (
    <QueryClientProvider client={queryClient ?? defaultClient}>
      <ColorModeProvider>
        <ChakraProvider value={system}>
          <Router {...routerProps}>{children}</Router>
        </ChakraProvider>
      </ColorModeProvider>
    </QueryClientProvider>
  );
}
