// isMac tells the platform for the shortcut hint: ⌘K on a Mac, Ctrl K elsewhere.
export function isMac(): boolean {
  const nav = navigator as Navigator & { userAgentData?: { platform?: string } };
  return /mac|iphone|ipad/i.test(nav.userAgentData?.platform || navigator.platform || "");
}

// isPaletteShortcut is Meta+K or Ctrl+K, with no other modifier.
export function isPaletteShortcut(e: KeyboardEvent): boolean {
  return (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k";
}
