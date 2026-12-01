import type { ReactNode } from "react";

import type { Query } from "../useQuery";
import { Section } from "./Section";
import { ErrorState, Loading } from "./States";

// Panel is a Section that loads on its own: its error, with Retry, stays here.
// actions sit in the header and show whatever the load state.
export function Panel<T>({ title, q, actions, children }: { title: string; q: Query<T>; actions?: ReactNode; children: (data: T) => ReactNode }) {
  return (
    <Section title={title} actions={actions}>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data !== undefined && children(q.data)}
    </Section>
  );
}
