import { FailureClass } from "./gen/ajs/v1/run_pb";

// classLabel turns FailureClass.RATE_LIMIT into "rate limit".
export function classLabel(c: FailureClass): string {
  return (FailureClass[c] ?? "UNSPECIFIED").toLowerCase().replace(/_/g, " ");
}
