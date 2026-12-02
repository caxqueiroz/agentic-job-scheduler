import { ThemeProvider, useTheme } from "next-themes";
import type { ReactNode } from "react";

export type ColorMode = "light" | "dark" | "system";

export const colorModeKey = "ajs.colorMode";

export function ColorModeProvider({ children }: { children: ReactNode }) {
  return (
    <ThemeProvider
      attribute="class"
      storageKey={colorModeKey}
      defaultTheme="system"
      enableSystem
      disableTransitionOnChange
    >
      {children}
    </ThemeProvider>
  );
}

// The hook lives beside its provider, as the colour-mode recipe does.
// eslint-disable-next-line react-refresh/only-export-components
export function useColorMode(): {
  mode: ColorMode;
  resolved: "light" | "dark";
  setMode: (m: ColorMode) => void;
} {
  const { theme, resolvedTheme, setTheme } = useTheme();
  return {
    mode: theme === "light" || theme === "dark" ? theme : "system",
    resolved: resolvedTheme === "dark" ? "dark" : "light",
    setMode: setTheme,
  };
}
