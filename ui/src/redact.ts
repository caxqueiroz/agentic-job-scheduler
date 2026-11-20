import type { JsonValue } from "@bufbuild/protobuf";

export const redacted = "••••";

// Keys whose values are never shown.
const secretKey = /secret|token|passw(or)?d|api[-_]?key|authorization|credential|private[-_]?key|cookie|session/i;

// Secrets inside free text (log lines, errors): the same token shapes as
// the server's explain.RedactText.
const secretText = [
  /\bbearer\s+[A-Za-z0-9._~+/=-]{8,}/gi,
  /\bajsw?_[A-Za-z0-9_-]{8,}/g,
  /\bsk-[A-Za-z0-9_-]{16,}/g,
  /\bgh[pousr]_[A-Za-z0-9]{20,}/g,
  /\bAKIA[0-9A-Z]{16}\b/g,
  /\bxox[abprs]-[A-Za-z0-9-]{10,}/g,
  /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}/g,
];
const secretPair =
  /\b([A-Za-z0-9_-]*(?:secret|token|passw(?:or)?d|api[-_]?key|authorization|credential|private[-_]?key|cookie|session)[A-Za-z0-9_-]*)("?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&"'}]+)/gi;

// redactText hides secrets inside a line of text.
export function redactText(text: string): string {
  let out = text;
  for (const re of secretText) {
    out = out.replace(re, redacted);
  }
  return out.replace(secretPair, (_m, key: string, sep: string) => `${key}${sep}${redacted}`);
}

// redact returns a copy of value with the values of secret-looking keys, at
// any depth, replaced by a placeholder.
export function redact(value: JsonValue): JsonValue {
  if (Array.isArray(value)) {
    return value.map(redact);
  }
  if (value !== null && typeof value === "object") {
    const out: { [k: string]: JsonValue } = {};
    for (const [k, v] of Object.entries(value)) {
      out[k] = secretKey.test(k) ? redacted : redact(v);
    }
    return out;
  }
  return value;
}
