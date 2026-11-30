import { Box, Flex, type SystemStyleObject } from "@chakra-ui/react";
import { useEffect, useRef } from "react";

import { formatCivilDate } from "../../civilDate";
import type { Weekday } from "../../gen/ajs/v1/calendar_pb";
import { civil } from "./dates";
import type { HolidayRow } from "./holidays";
import { businessDays, dayKind, monthColumns, yearWeeks } from "./yearGrid";

// The square colours, shared by the heatmap and its legend. Business days are
// the card colour with a border, weekends grey, holidays the "waiting" purple.
const colors = {
  business: { fill: "card.bg", stroke: { base: "#CFD8E3", _dark: "#334155" } },
  weekend: { fill: { base: "#CBD5E1", _dark: "#3B4A5E" }, stroke: { base: "#CBD5E1", _dark: "#3B4A5E" } },
  holiday: { fill: "state.waiting.solid", stroke: "state.waiting.solid" },
} as const;

const heatmapCss: SystemStyleObject = {
  "& [data-kind=business]": colors.business,
  "& [data-kind=weekend]": colors.weekend,
  "& [data-kind=holiday]": colors.holiday,
  // The brand blue is dim on the dark card, so the ring uses the link blue there.
  "& [data-ring]": { fill: "none", stroke: { base: "brand.solid", _dark: "link" } },
  "& text": { fill: "fg.muted" },
};

const shortMonths = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const dayLabels: [number, string][] = [
  [0, "Mon"],
  [2, "Wed"],
  [4, "Fri"],
];

const sizes = {
  // 14 px squares with month and weekday labels.
  full: { cell: 14, gap: 2, left: 30, top: 18, radius: 3 },
  // 6 px squares, no labels: the calendar cards.
  micro: { cell: 6, gap: 1, left: 0, top: 0, radius: 1.5 },
} as const;

type Props = {
  year: number;
  weekend: readonly Weekday[];
  // Holidays of any year; only year's are drawn.
  holidays: readonly HolidayRow[];
  today: Date;
  size?: keyof typeof sizes;
};

function squareTitle(date: string, kind: string, name: string | undefined): string {
  const day = formatCivilDate(date);
  if (name !== undefined) return `${day} · ${name}`;
  return kind === "weekend" ? `${day} · weekend` : day;
}

// YearHeatmap draws a year GitHub-style: one column per week (Monday on
// top), one square per day. Weekends are grey, holidays purple with their
// name on hover, today ringed in the brand colour. It is an SVG that scales
// down to fit narrow screens and never grows past its natural size.
export function YearHeatmap({ year, weekend, holidays, today, size = "full" }: Props) {
  const s = sizes[size];
  const full = size === "full";
  const step = s.cell + s.gap;
  const weeks = yearWeeks(year);
  const ofYear = holidays.filter((h) => h.date.startsWith(`${year}-`));
  const names = new Map(ofYear.map((h) => [h.date, h.name]));
  const todayKey = civil(today.getFullYear(), today.getMonth() + 1, today.getDate());
  // A few pixels on the right so today's ring is not clipped in late December.
  const width = s.left + weeks.length * step - s.gap + 3;
  const height = s.top + 7 * step - s.gap;
  const biz = businessDays(year, weekend, ofYear);
  const label = `Year ${year}: ${biz} business days, ${ofYear.length} ${ofYear.length === 1 ? "holiday" : "holidays"}`;
  const ring = (() => {
    for (const [col, week] of weeks.entries()) {
      const row = week.indexOf(todayKey);
      if (row >= 0) return { x: s.left + col * step, y: s.top + row * step };
    }
    return null;
  })();
  const pad = full ? 1.5 : 1;

  // When the heatmap scrolls (phones), open it on today's week.
  const box = useRef<HTMLDivElement>(null);
  const ringX = ring?.x;
  useEffect(() => {
    const el = box.current;
    if (!el || ringX === undefined || el.scrollWidth <= el.clientWidth) return;
    el.scrollLeft = (ringX / width) * el.scrollWidth - el.clientWidth / 2;
  }, [ringX, width]);

  return (
    // On phones the full heatmap keeps readable labels (at least 640 px wide)
    // and scrolls inside its own box; the page never scrolls sideways.
    <Box ref={box} css={heatmapCss} lineHeight="0" overflowX={full ? "auto" : undefined} pt="2px" pb={full ? "2" : undefined}>
      <svg
        role="img"
        aria-label={label}
        viewBox={`0 0 ${width} ${height}`}
        width={width}
        height={height}
        style={{ width: "100%", minWidth: full ? "640px" : undefined, maxWidth: `${width}px`, height: "auto", overflow: "visible" }}
      >
        {full &&
          monthColumns(weeks).map((col, m) => (
            <text key={m} data-month={m + 1} x={s.left + col * step} y={11} fontSize="11">
              {shortMonths[m]}
            </text>
          ))}
        {full &&
          dayLabels.map(([row, text]) => (
            <text key={text} x={0} y={s.top + row * step + s.cell - 3} fontSize="10">
              {text}
            </text>
          ))}
        {weeks.map((week, col) =>
          week.map((date, row) => {
            if (date === null) return null;
            const kind = dayKind(date, weekend, names);
            const name = names.get(date);
            return (
              <rect
                key={date}
                data-date={date}
                data-kind={kind}
                data-today={date === todayKey ? "true" : undefined}
                x={s.left + col * step + 0.5}
                y={s.top + row * step + 0.5}
                width={s.cell - 1}
                height={s.cell - 1}
                rx={s.radius}
                strokeWidth={1}
              >
                {(full || name !== undefined) && <title>{squareTitle(date, kind, name)}</title>}
              </rect>
            );
          }),
        )}
        {ring && (
          <rect
            data-ring
            aria-hidden
            x={ring.x - pad}
            y={ring.y - pad}
            width={s.cell + 2 * pad}
            height={s.cell + 2 * pad}
            rx={s.radius + 1}
            strokeWidth={full ? 2 : 1.5}
            pointerEvents="none"
          />
        )}
      </svg>
    </Box>
  );
}

// HeatmapLegend names the heatmap's colours.
export function HeatmapLegend() {
  return (
    <Flex as="ul" aria-label="Legend" listStyleType="none" gap="4" wrap="wrap" fontSize="12px" color="fg.muted">
      <LegendItem label="Business day" css={{ bg: colors.business.fill, borderColor: colors.business.stroke }} />
      <LegendItem label="Weekend" css={{ bg: colors.weekend.fill, borderColor: colors.weekend.stroke }} />
      <LegendItem label="Holiday" css={{ bg: colors.holiday.fill, borderColor: colors.holiday.stroke }} />
      <LegendItem label="Today" css={{ bg: "transparent", borderColor: { base: "brand.solid", _dark: "link" }, borderWidth: "2px" }} />
    </Flex>
  );
}

function LegendItem({ label, css }: { label: string; css: SystemStyleObject }) {
  return (
    <Flex as="li" align="center" gap="1.5">
      <Box w="12px" h="12px" rounded="3px" borderWidth="1px" css={css} aria-hidden />
      {label}
    </Flex>
  );
}
