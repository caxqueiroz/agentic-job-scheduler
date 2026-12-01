import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { Box, Flex, Grid, Link, Stack, Text, type SystemStyleObject } from "@chakra-ui/react";
import { Fragment, type ReactNode } from "react";
import { LuCalendar, LuClock, LuLayoutGrid, LuTriangleAlert } from "react-icons/lu";
import { Link as RouterLink } from "react-router";

import { classLabel } from "../../failureClass";
import type { GetFailureStatsResponse } from "../../gen/ajs/v1/insights_pb";
import { StatsBucket } from "../../gen/ajs/v1/insights_pb";
import { FailureClass, RunStatus } from "../../gen/ajs/v1/run_pb";
import { linkStyle } from "../../theme";
import { localDayKey } from "../../time";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { panelOf } from "../home/panel";
import { HomeCard } from "../home/parts";
import { runsHref } from "./drill";
import { colorStep, colorSteps, columnsFor, dayTotals, hourGrid, jobDayGrid, monthGrid, monthsIn, type JobDay, type Month } from "./heatmaps";
import { browserZone, nullIfNotFound, type InsightsRange } from "./params";

const failed = [RunStatus.FAILED];
const emptyText = "No failures in this range";

// The red ramp: the failed state's solid, mixed with the card at 40, 60 and
// 80 %, then solid. Zero is a slate grey (the calendar heatmap's border
// greys) that stands clear of the card in both themes, so empty cells read
// as empty and the first red step stands clear of zero.
const mix = (p: number) => `color-mix(in srgb, var(--chakra-colors-state-failed-solid) ${p}%, transparent)`;
const ramp = [{ base: "#E2E8F0", _dark: "#334155" }, mix(40), mix(60), mix(80), "state.failed.solid"] as const;

const rampCss: SystemStyleObject = {
  ...Object.fromEntries(ramp.map((bg, i) => [`& [data-step='${i}']`, { bg }])),
  "& a[data-step]:focus-visible": { outline: "2px solid", outlineColor: "link", outlineOffset: "1px" },
};

// A heat cell: a link when it has runs to open, else a box with the count
// on hover, and an img with that label too when named is set.
function Cell({
  step,
  label,
  href,
  h = "14px",
  children,
  color,
  named,
}: {
  step: number;
  label: string;
  href?: string;
  h?: string;
  children?: ReactNode;
  color?: string;
  named?: boolean;
}) {
  const box = { display: "flex", alignItems: "center", justifyContent: "center", h, minW: "0", rounded: "2px", fontSize: "11px", fontVariantNumeric: "tabular-nums" } as const;
  if (href) {
    return (
      // One style object, so the cell's text colour (readable on the red)
      // plainly overrides the link blue.
      <Link asChild css={{ ...linkStyle, ...box, ...(color ? { color, _hover: { textDecoration: "none", color } } : {}) }}>
        <RouterLink to={href} aria-label={label} title={label} data-step={step}>
          {children}
        </RouterLink>
      </Link>
    );
  }
  return (
    <Box {...box} color={color} title={label} data-step={step} role={named ? "img" : undefined} aria-label={named ? label : undefined}>
      {children}
    </Box>
  );
}

// Legend names the ramp: fewer failures on the left, more on the right.
function Legend() {
  return (
    <Flex align="center" gap="1" fontSize="11px" color="fg.muted" css={rampCss}>
      Fewer
      {ramp.map((_, i) => (
        <Box key={i} data-step={i} w="10px" h="10px" rounded="2px" aria-hidden />
      ))}
      More
    </Flex>
  );
}

type Props = { range: InsightsRange; job: string };

// FailurePatterns is the four failure cards of the range and job, from one
// GetFailureStats call: failures by job and day, by hour of the week, a
// month calendar and by cause. Cells and bars open the failed runs behind
// them. An unknown job renders nothing: Trends already says so.
export function FailurePatterns({ range, job }: Props) {
  const { insights } = useClients();
  const q = useQuery(`insights:failures:${job}:${range.from.getTime()}:${range.to.getTime()}`, () =>
    nullIfNotFound(
      insights.getFailureStats({
        jobName: job,
        from: timestampFromMs(range.from.getTime()),
        to: timestampFromMs(range.to.getTime()),
        timeZone: browserZone(),
      }),
    ),
  );
  if (q.data === null) return null;
  const panel = panelOf(q);
  const data = q.data;
  const empty = data !== undefined && data.total === 0;
  const cells: JobDay[] = (data?.byJobDay ?? []).map((c) => ({ job: c.jobName, day: new Date(c.day ? timestampMs(c.day) : 0), failed: c.failed }));
  const weekly = range.bucket === StatsBucket.WEEK;
  const card = (title: string, icon: typeof LuClock, body: (d: GetFailureStatsResponse) => ReactNode, actions?: ReactNode) => (
    <HomeCard title={title} icon={icon} q={panel} actions={data && !empty && actions}>
      {empty ? (
        <Text color="fg.muted" fontSize="13px">
          {emptyText}
        </Text>
      ) : (
        data && body(data)
      )}
    </HomeCard>
  );
  return (
    <Box as="section" aria-label="Failure patterns">
      <Grid templateColumns={{ base: "minmax(0, 1fr)", lg: "repeat(2, minmax(0, 1fr))" }} gap="4">
        <Box gridColumn={{ lg: "span 2" }}>
          {card(weekly ? "Failures by job and week" : "Failures by job and day", LuLayoutGrid, () => <JobDayHeatmap cells={cells} range={range} weekly={weekly} />, <Legend />)}
        </Box>
        {card("Failures by hour of week", LuClock, (d) => <HourHeatmap data={d} />, <Legend />)}
        {card("Failure calendar", LuCalendar, () => <MonthCalendars cells={cells} range={range} job={job} />, <Legend />)}
        <Box gridColumn={{ lg: "span 2" }}>{card("Failures by cause", LuTriangleAlert, (d) => <Causes data={d} range={range} job={job} />)}</Box>
      </Grid>
    </Box>
  );
}

// JobDayHeatmap is a row per job and a column per day (or week): the cell
// opens the job's failed runs of that day or week.
function JobDayHeatmap({ cells, range, weekly }: { cells: JobDay[]; range: InsightsRange; weekly: boolean }) {
  const cols = columnsFor(range);
  const rows = jobDayGrid(cells, cols);
  // A loop, not Math.max(...): jobs × days can pass the argument limit.
  const max = rows.reduce((m, r) => r.counts.reduce((a, n) => Math.max(a, n), m), 0);
  const name = (i: number) => (weekly ? `week of ${localDayKey(cols[i].from)}` : localDayKey(cols[i].from));
  return (
    <Box overflowX="auto" pb="1">
      <Grid templateColumns={`minmax(80px, 160px) repeat(${cols.length}, minmax(6px, 1fr))`} gap="2px" alignItems="center" minW={`${100 + cols.length * 8}px`} css={rampCss}>
        {rows.map((r) => (
          <Fragment key={r.job}>
            <Text fontSize="12px" truncate title={r.job} pe="2">
              {r.job}
            </Text>
            {r.counts.map((n, i) => {
              const label = `${r.job}, ${name(i)}: ${n} failed`;
              const href = n > 0 ? runsHref({ job: r.job, statuses: failed, from: cols[i].from, to: cols[i].to }) : undefined;
              return <Cell key={i} step={colorStep(n, max)} label={label} href={href} />;
            })}
          </Fragment>
        ))}
        {cols.length > 0 && (
          <>
            <Box />
            <Flex gridColumn="2 / -1" justify="space-between" fontSize="11px" color="fg.muted" fontVariantNumeric="tabular-nums" gap="2">
              <span>{localDayKey(cols[0].from)}</span>
              <span>{localDayKey(cols[cols.length - 1].from)}</span>
            </Flex>
          </>
        )}
      </Grid>
    </Box>
  );
}

const weekdays = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
const pad = (n: number) => String(n).padStart(2, "0");

// HourHeatmap is the week by local hour, Monday on top. The Runs page has no
// hour filter, so its cells only show their count: on hover, and to screen
// readers as an img label on the cells with failures.
function HourHeatmap({ data }: { data: GetFailureStatsResponse }) {
  const g = hourGrid(data.byHourOfWeek);
  const max = Math.max(0, ...g.flat());
  return (
    <Box overflowX="auto" pb="1">
      <Grid templateColumns="32px repeat(24, minmax(8px, 1fr))" gap="2px" alignItems="center" minW="280px" css={rampCss}>
        <Box />
        {g[0].map((_, h) => (
          <Text key={h} fontSize="11px" color="fg.muted" fontVariantNumeric="tabular-nums" overflow="visible" whiteSpace="nowrap">
            {h % 6 === 0 ? pad(h) : ""}
          </Text>
        ))}
        {g.map((row, d) => (
          <Fragment key={d}>
            <Text fontSize="11px" color="fg.muted">
              {weekdays[d]}
            </Text>
            {row.map((n, h) => (
              <Cell key={h} step={colorStep(n, max)} label={`${weekdays[d]} ${pad(h)}:00: ${n} failed`} named={n > 0} />
            ))}
          </Fragment>
        ))}
      </Grid>
    </Box>
  );
}

const monthNames = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];

// MonthCalendars is a month grid per month of the range, the most recent
// three. Days in the range are shaded by failures (every job's, or the
// chosen job's); a day with failures opens them.
function MonthCalendars({ cells, range, job }: { cells: JobDay[]; range: InsightsRange; job: string }) {
  const totals = dayTotals(cells);
  const months = monthsIn(range);
  const inRange = (d: Date) => d >= range.from && d < range.to;
  const dateOf = (key: string) => {
    const [y, m, d] = key.split("-").map(Number);
    return new Date(y, m - 1, d);
  };
  let max = 0;
  for (const { year, month } of months) {
    for (const key of monthGrid(year, month).flat()) if (key && inRange(dateOf(key))) max = Math.max(max, totals.get(key) ?? 0);
  }
  return (
    <Flex gap="6" wrap="wrap">
      {months.map((m) => (
        <MonthGrid key={`${m.year}-${m.month}`} month={m} totals={totals} max={max} inRange={inRange} dateOf={dateOf} job={job} />
      ))}
    </Flex>
  );
}

type MonthProps = {
  month: Month;
  totals: Map<string, number>;
  max: number;
  inRange: (d: Date) => boolean;
  dateOf: (key: string) => Date;
  job: string;
};

function MonthGrid({ month, totals, max, inRange, dateOf, job }: MonthProps) {
  return (
    <Box>
      <Text fontSize="12px" fontWeight="semibold" mb="1">
        {`${monthNames[month.month - 1]} ${month.year}`}
      </Text>
      <Grid templateColumns="repeat(7, 28px)" gap="2px" css={rampCss}>
        {weekdays.map((w) => (
          <Text key={w} fontSize="11px" color="fg.muted" textAlign="center">
            {w.slice(0, 2)}
          </Text>
        ))}
        {monthGrid(month.year, month.month)
          .flat()
          .map((key, i) => {
            if (key === null) return <Box key={i} />;
            const from = dateOf(key);
            const day = String(from.getDate());
            if (!inRange(from)) {
              return (
                <Flex key={key} h="28px" align="center" justify="center" fontSize="11px" color="fg.muted">
                  {day}
                </Flex>
              );
            }
            const n = totals.get(key) ?? 0;
            const step = colorStep(n, max);
            const href = n > 0 ? runsHref({ job: job || undefined, statuses: failed, from, to: new Date(from.getFullYear(), from.getMonth(), from.getDate() + 1) }) : undefined;
            // White reads on the solid red; the lighter shades take the normal text colour.
            return (
              <Cell key={key} step={step} label={`${key}: ${n} failed`} href={href} h="28px" color={step === colorSteps ? "white" : "fg"}>
                {day}
              </Cell>
            );
          })}
      </Grid>
    </Box>
  );
}

// unknownCause names UNSPECIFIED: failed runs the classifier looked at but
// could not class (their stored data was broken). They are real failures and
// are not counted in unclassified.
const unknownCause = "unknown cause";

// Causes is a bar per failure class, longest first: each opens the range's
// failed runs of that class. The Runs page has no filter for an unknown
// cause, so that bar opens every failed run of the range. Failures not
// classified yet are counted below.
function Causes({ data, range, job }: { data: GetFailureStatsResponse; range: InsightsRange; job: string }) {
  const classes = data.byClass.filter((c) => c.failed > 0);
  const max = Math.max(0, ...classes.map((c) => c.failed));
  return (
    <Stack gap="1.5">
      {classes.map((c) => {
        const unknown = c.failureClass === FailureClass.UNSPECIFIED;
        const label = unknown ? unknownCause : classLabel(c.failureClass);
        const href = runsHref({ job: job || undefined, statuses: failed, classes: unknown ? [] : [c.failureClass], from: range.from, to: range.to });
        return (
          <Link key={c.failureClass} asChild css={linkStyle} display="grid" gridTemplateColumns="minmax(96px, 160px) minmax(0, 1fr) 48px" alignItems="center" gap="3" fontSize="13px">
            <RouterLink to={href} aria-label={`${label}: ${c.failed} failed`}>
              <Text as="span" truncate>
                {label}
              </Text>
              <Box as="span" display="block" h="10px" rounded="2px" bg="bg.muted" overflow="hidden">
                <Box as="span" display="block" h="full" w={`${(c.failed * 100) / max}%`} bg="state.failed.solid" />
              </Box>
              <Text as="span" color="fg" textAlign="end" fontVariantNumeric="tabular-nums">
                {c.failed}
              </Text>
            </RouterLink>
          </Link>
        );
      })}
      {data.unclassified > 0 && (
        <Text fontSize="12px" color="fg.muted">
          {`${data.unclassified} still being classified`}
        </Text>
      )}
    </Stack>
  );
}
