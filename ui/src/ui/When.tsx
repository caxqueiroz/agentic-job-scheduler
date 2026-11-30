import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import { none } from "../format";
import { stamp, utcTitle } from "../time";

// When shows an instant as the app's stamp (browser zone) with UTC on hover,
// or a dash. A label goes before the time, inside the same element.
export function When({ at, ms, label }: { at?: Timestamp; ms?: number | null; label?: string }) {
  const v = ms ?? (at ? timestampMs(at) : null);
  if (v === null || v === undefined) {
    return <>{none}</>;
  }
  const d = new Date(v);
  return (
    <time dateTime={d.toISOString()} title={utcTitle(d)}>
      {label ? `${label} ${stamp(d)}` : stamp(d)}
    </time>
  );
}
