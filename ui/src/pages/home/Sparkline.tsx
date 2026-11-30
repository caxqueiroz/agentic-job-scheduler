import { Box } from "@chakra-ui/react";

export type HourBar = { label: string; succeeded: number; failed: number };

// HourBars is a strip of one bar per hour, as wide as its card: the height is
// the hour's finished runs (at least 15% when there are any) and the red top
// is the failed share. Hovering a bar names the hour, the counts and the rate.
// An hour with no finished runs is a faint stub. Plain SVG, no chart library.
export function HourBars({ bars, label, height = 32 }: { bars: readonly HourBar[]; label: string; height?: number }) {
  const n = Math.max(bars.length, 1);
  const pitch = 10;
  const gap = 3;
  const width = n * pitch;
  const max = Math.max(1, ...bars.map((b) => b.succeeded + b.failed));
  return (
    <Box role="img" aria-label={label} w="full" h={`${height}px`}>
      <svg width="100%" height={height} viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" style={{ display: "block" }}>
        {bars.map((b, i) => {
          const done = b.succeeded + b.failed;
          const x = i * pitch + gap / 2;
          const w = pitch - gap;
          if (done === 0) {
            return (
              <rect key={i} x={x} y={height - 2} width={w} height={2} rx={1} fill="var(--chakra-colors-card-border)">
                <title>{`${b.label}: no finished runs`}</title>
              </rect>
            );
          }
          const h = Math.max(0.15, done / max) * height;
          const failH = (b.failed / done) * h;
          const rate = Math.round((b.succeeded * 100) / done);
          return (
            <g key={i}>
              <rect data-bucket="" x={x} y={height - h} width={w} height={h} rx={1} fill="var(--chakra-colors-state-succeeded-solid)">
                <title>{`${b.label}: ${b.succeeded} succeeded, ${b.failed} failed (${rate}%)`}</title>
              </rect>
              {b.failed > 0 && <rect x={x} y={height - h} width={w} height={Math.max(failH, 2)} rx={1} fill="var(--chakra-colors-state-failed-solid)" pointerEvents="none" />}
            </g>
          );
        })}
      </svg>
    </Box>
  );
}
