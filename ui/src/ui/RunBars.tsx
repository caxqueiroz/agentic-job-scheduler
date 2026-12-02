import { durationMs } from "@bufbuild/protobuf/wkt";
import { Box, Flex, Text } from "@chakra-ui/react";

import { formatDuration } from "../format";
import type { RunBrief } from "../gen/ajs/v1/insights_pb";
import { runStatus } from "../status";
import { statusStyle } from "../theme";
import { stampOf } from "../time";
import { AppLink } from "./AppLink";

const minHeight = 15;

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

// RunBars is a strip of a job's recent runs. Runs come newest first and are
// drawn oldest to newest, left to right. A bar's height is its duration
// against the longest in the strip (minimum 15%); its colour is the state
// solid, and the label gives the status in words. Bars are 4 px wide with a
// 3 px gap, bottom-aligned in a box of `height` px (40 by default).
export function RunBars({ runs, height = 40 }: { runs: RunBrief[]; height?: number }) {
  if (runs.length === 0) {
    return (
      <Text color="fg.muted" fontSize="sm">
        No runs yet
      </Text>
    );
  }
  const durations = runs.map((r) => (r.duration ? durationMs(r.duration) : null));
  const longest = Math.max(0, ...durations.map((d) => d ?? 0));
  const bars = runs.map((r, i) => ({ r, ms: durations[i] })).reverse();
  return (
    <Flex role="list" aria-label="Recent runs" align="flex-end" gap="3px" style={{ height }}>
      {bars.map(({ r, ms }) => {
        const [status] = runStatus(r.status);
        const state = statusStyle(status).state;
        const label = `${capitalize(status)} · ${ms === null ? "not started" : formatDuration(ms)} · ${stampOf(r.startedAt ?? r.createdAt)}`;
        const height = ms === null || longest === 0 ? minHeight : Math.max(minHeight, (ms / longest) * 100);
        return (
          <Box key={r.id} role="listitem" h="full" w="4px" flexShrink={0} display="flex" alignItems="flex-end">
            <AppLink to={`/runs/${r.id}`} label={label} fill>
              <Box
                data-status={status}
                w="full"
                rounded="sm"
                style={{ height: `${height}%` }}
                bg={`state.${state}.solid`}
              />
            </AppLink>
          </Box>
        );
      })}
    </Flex>
  );
}
