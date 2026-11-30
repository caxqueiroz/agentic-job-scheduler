import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { App } from "./App.tsx";
import { Providers } from "./providers.tsx";
import "./styles.css";

const root = document.getElementById("root");
if (!root) {
  throw new Error("root element #root not found");
}

createRoot(root).render(
  <StrictMode>
    <Providers>
      <App />
    </Providers>
  </StrictMode>,
);
