import { FailureClass } from "./gen/ajs/v1/run_pb";

// classLabel turns FailureClass.RATE_LIMIT into "rate limit".
export function classLabel(c: FailureClass): string {
  return (FailureClass[c] ?? "UNSPECIFIED").toLowerCase().replace(/_/g, " ");
}

// failureClasses is every class a failed run can have, in enum order: the
// Runs page's Cause filter.
export const failureClasses: readonly FailureClass[] = Object.values(FailureClass).filter(
  (v): v is FailureClass => typeof v === "number" && v !== FailureClass.UNSPECIFIED,
);
