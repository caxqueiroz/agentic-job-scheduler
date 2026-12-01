import { Scope } from "../../gen/ajs/v1/token_pb";

// maxNameLength is tokens.MaxNameLength on the server, which checks len(name):
// UTF-8 bytes, not characters.
export const maxNameLength = 200;

// nameBytes is the length the server sees.
export function nameBytes(name: string): number {
  return new TextEncoder().encode(name).length;
}

export const scopeOptions: { scope: Scope; label: string; hint: string }[] = [
  { scope: Scope.READ, label: "Read", hint: "See jobs, runs and logs" },
  {
    scope: Scope.RUN,
    label: "Run",
    hint: "Start, cancel and retry runs; send events",
  },
  { scope: Scope.APPROVE, label: "Approve", hint: "Decide approvals" },
  {
    scope: Scope.ADMIN,
    label: "Admin",
    hint: "Manage tokens, webhooks and alerts",
  },
];

export function scopeLabel(s: Scope): string {
  return scopeOptions.find((o) => o.scope === s)?.label ?? "Unknown";
}
