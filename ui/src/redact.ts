import type { JsonValue } from "@bufbuild/protobuf";

export const redacted = "••••";

// Keys whose values are never shown.
const secretKey = /secret|token|passw(or)?d|api[-_]?key|authorization|credential|private[-_]?key|cookie|session/i;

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
