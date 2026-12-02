export type DiffLine = { n: number; text: string };
export type DiffRow = {
  kind: "same" | "removed" | "added" | "changed";
  left?: DiffLine;
  right?: DiffLine;
};

// The most lines per side diffLines accepts: the LCS table is n*m cells.
export const diffLimit = 5000;

// formatSpec pretty-prints JSON text with 2-space indentation and object keys
// sorted recursively. Text that does not parse is returned unchanged.
export function formatSpec(raw: string): string {
  try {
    return JSON.stringify(sortKeys(JSON.parse(raw)), null, 2);
  } catch {
    return raw;
  }
}

function sortKeys(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(sortKeys);
  if (v !== null && typeof v === "object") {
    const o = v as Record<string, unknown>;
    return Object.fromEntries(
      Object.keys(o)
        .sort()
        .map((k) => [k, sortKeys(o[k])]),
    );
  }
  return v;
}

// diffLines compares two texts line by line with a longest-common-subsequence
// table, O(n*m). A run of removed lines directly followed by a run of added
// lines pairs up into "changed" rows. It returns null when either side has
// more than diffLimit lines.
export function diffLines(a: string[], b: string[]): DiffRow[] | null {
  if (a.length > diffLimit || b.length > diffLimit) return null;
  const n = a.length;
  const m = b.length;
  const w = m + 1;
  // lcs[i*w+j] is the LCS length of a[i:] and b[j:].
  const lcs = new Uint16Array((n + 1) * w);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      lcs[i * w + j] =
        a[i] === b[j]
          ? lcs[(i + 1) * w + j + 1] + 1
          : Math.max(lcs[(i + 1) * w + j], lcs[i * w + j + 1]);
    }
  }

  const rows: DiffRow[] = [];
  let removed: DiffLine[] = [];
  let added: DiffLine[] = [];
  const flush = () => {
    const pairs = Math.min(removed.length, added.length);
    for (let k = 0; k < pairs; k++)
      rows.push({ kind: "changed", left: removed[k], right: added[k] });
    for (const left of removed.slice(pairs))
      rows.push({ kind: "removed", left });
    for (const right of added.slice(pairs)) rows.push({ kind: "added", right });
    removed = [];
    added = [];
  };
  let i = 0;
  let j = 0;
  while (i < n || j < m) {
    if (i < n && j < m && a[i] === b[j]) {
      flush();
      rows.push({
        kind: "same",
        left: { n: i + 1, text: a[i] },
        right: { n: j + 1, text: b[j] },
      });
      i++;
      j++;
    } else if (
      j >= m ||
      (i < n && lcs[(i + 1) * w + j] >= lcs[i * w + j + 1])
    ) {
      removed.push({ n: i + 1, text: a[i] });
      i++;
    } else {
      added.push({ n: j + 1, text: b[j] });
      j++;
    }
  }
  flush();
  return rows;
}
