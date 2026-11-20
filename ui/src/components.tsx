import type { JsonValue } from "@bufbuild/protobuf";
import type { ReactNode } from "react";

import { redact } from "./redact";
import type { Tone } from "./status";

export function Badge({ label, tone }: { label: string; tone: Tone }) {
  return <span className={`badge badge-${tone}`}>{label}</span>;
}

export function ErrorBox({ message }: { message: string | null }) {
  if (!message) {
    return null;
  }
  return (
    <p role="alert" className="error">
      {message}
    </p>
  );
}

export function Loading({ show }: { show: boolean }) {
  return show ? <p className="muted">Loading…</p> : null;
}

// NotReported marks data the backend does not provide yet.
export function NotReported() {
  return <span className="muted">not reported yet</span>;
}

export function Section({ title, children, id }: { title: string; children: ReactNode; id?: string }) {
  return (
    <section className="card" id={id}>
      <h2>{title}</h2>
      {children}
    </section>
  );
}

// Facts renders label/value pairs.
export function Facts({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="facts">
      {items.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  );
}

// JsonView shows a JSON value with secret-looking keys redacted.
export function JsonView({ value }: { value: JsonValue | undefined }) {
  if (value === undefined) {
    return <span className="muted">none</span>;
  }
  return <pre className="json">{JSON.stringify(redact(value), null, 2)}</pre>;
}
