// splitPercent turns counts into whole percentages that add up to 100 (the
// largest-remainder method; the earlier entry wins a tie). All zeros give zeros.
export function splitPercent(counts: readonly number[]): number[] {
  const total = counts.reduce((a, b) => a + b, 0);
  if (total === 0) {
    return counts.map(() => 0);
  }
  const exact = counts.map((c) => (c * 100) / total);
  const out = exact.map(Math.floor);
  let left = 100 - out.reduce((a, b) => a + b, 0);
  const order = exact.map((e, i) => ({ i, r: e - Math.floor(e) })).sort((a, b) => b.r - a.r || a.i - b.i);
  for (const { i } of order) {
    if (left === 0) break;
    out[i]++;
    left--;
  }
  return out;
}
