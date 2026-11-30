import type { ReactNode } from "react";

import type { Query } from "../useQuery";
import { Section } from "./Section";
import { ErrorState, Loading } from "./States";

// Panel is a Section that loads on its own: its error, with Retry, stays here.
export function Panel<T>({ title, q, children }: { title: string; q: Query<T>; children: (data: T) => ReactNode }) {
  return (
    <Section title={title}>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data !== undefined && children(q.data)}
    </Section>
  );
}
