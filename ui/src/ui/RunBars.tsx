import { durationMs } from "@bufbuild/protobuf/wkt";
import { Box, Flex, Text } from "@chakra-ui/react";

import { formatDuration, formatTime } from "../format";
import type { RunBrief } from "../gen/ajs/v1/insights_pb";
import { runStatus } from "../status";
import { statusStyle } from "../theme";
import { AppLink } from "./AppLink";

const minHeight = 15;

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

// RunBars is a strip of a job's recent runs. Runs come newest first and are
// drawn oldest to newest, left to right. A bar's height is its duration
// against the longest in the strip; its colour is the status colour, and the
// label gives the status in words.
export function RunBars({ runs }: { runs: RunBrief[] }) {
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
    <Flex role="list" aria-label="Recent runs" align="flex-end" gap="1" h="8">
      {bars.map(({ r, ms }) => {
        const [status] = runStatus(r.status);
        const palette = statusStyle(status).palette;
        const label = `${capitalize(status)} · ${ms === null ? "not started" : formatDuration(ms)} · ${formatTime(r.createdAt)}`;
        const height = ms === null || longest === 0 ? minHeight : Math.max(minHeight, (ms / longest) * 100);
        return (
          <Box key={r.id} role="listitem" h="full" w="2" display="flex" alignItems="flex-end">
            <AppLink to={`/runs/${r.id}`} label={label} fill>
              <Box
                data-status={status}
                w="full"
                rounded="sm"
                style={{ height: `${height}%` }}
                bg={`status.${palette}.fg`}
              />
            </AppLink>
          </Box>
        );
      })}
    </Flex>
  );
}
