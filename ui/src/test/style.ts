// rgb turns a token's hex value (#173da6) into a computed colour.
export function rgb(hex: string): string {
  const n = parseInt(hex.trim().slice(1), 16);
  return `rgb(${n >> 16}, ${(n >> 8) & 255}, ${n & 255})`;
}

// rootToken is the value of a CSS variable on <html>, in the current mode.
export function rootToken(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name);
}

// accent is the computed colour of the link accent, blue.fg, in the current mode.
export function accent(): string {
  return rgb(rootToken("--chakra-colors-blue-fg"));
}
