const months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

// shortDate turns an ISO day ("2026-11-03") into "Nov 3"; any other label is
// left as it is.
export function shortDate(label: string): string {
  const m = /^\d{4}-(\d{2})-(\d{2})$/.exec(label);
  if (!m || Number(m[1]) < 1 || Number(m[1]) > 12) return label;
  return `${months[Number(m[1]) - 1]} ${Number(m[2])}`;
}
