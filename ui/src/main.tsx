import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { App } from "./App.tsx";
import { installPreloadReload } from "./chunkReload.ts";
import { Providers } from "./providers.tsx";

const root = document.getElementById("root");
if (!root) {
  throw new Error("root element #root not found");
}

// A chunk missing after a redeploy reloads the app once (chunkReload.ts).
installPreloadReload();

createRoot(root).render(
  <StrictMode>
    <Providers>
      <App />
    </Providers>
  </StrictMode>,
);
