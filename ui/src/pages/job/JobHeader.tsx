import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Box, Flex, Heading, Icon, Switch, Text } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useState, type ReactNode } from "react";
import { LuWorkflow } from "react-icons/lu";

import { errorMessage, hasScope } from "../../api";
import { none } from "../../format";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { runStatus } from "../../status";
import { AppLink } from "../../ui/AppLink";
import { StateIcon } from "../../ui/StateIcon";
import { useQuery } from "../../useQuery";
import { useClients, useSession } from "../../useSession";
import { stamp, stampUtc } from "./stamp";

const needsRun = "Needs a token with the run scope";

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Box minW="0" fontSize="13px">
      <Text fontSize="11px" color="fg.muted">
        {label}
      </Text>
      <Box overflowWrap="anywhere">{children}</Box>
    </Box>
  );
}

// useSchedule shares its key with the Schedule tab and the Overview, so one
// request serves all three.
export function useSchedule(name: string) {
  const { schedules } = useClients();
  return useQuery(`schedule:${name}`, () =>
    schedules.getSchedule({ jobName: name }).then(
      (r) => r.schedule ?? null,
      (err: unknown) => {
        if (ConnectError.from(err).code === Code.NotFound) return null;
        throw err;
      },
    ),
  );
}

// JobHeader is the card on top of the right pane: the job's icon and name, the
// pause switch, and a row of facts. The schedule is in words, never cron.
export function JobHeader({ name, description, version }: { name: string; description?: string; version: number }) {
  const { runs, jobs, schedules } = useClients();
  const { session } = useSession();
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const schedule = useSchedule(name);
  const latest = useQuery(`latest-run:${name}`, () => runs.listRuns({ jobName: name, pageSize: 1 }), { pollMs: () => 30_000 });
  const job = useQuery(`job:${name}`, () => jobs.getJob({ name }));
  const [pauseError, setPauseError] = useState<string | null>(null);

  const s = schedule.data;
  const run = latest.data?.runs[0];
  const latestVersion = job.data?.job?.latestVersion || version;
  const next = s && !s.paused && !s.nextRunTimesUnavailable ? s.nextRunTimes[0] : undefined;

  const toggle = async () => {
    if (!s) return;
    setPauseError(null);
    try {
      if (s.paused) await schedules.resumeSchedule({ jobName: name });
      else await schedules.pauseSchedule({ jobName: name, note: "" });
      schedule.reload();
    } catch (err) {
      setPauseError(`Couldn't ${s.paused ? "resume" : "pause"} ${name}: ${errorMessage(err)}`);
    }
  };

  let scheduleText = none;
  if (s) scheduleText = s.description || none;
  else if (s === null) scheduleText = "Runs when triggered";

  return (
    <Box borderWidth="1px" borderColor="card.border" bg="card.bg" rounded="md" p="3" mb="3" minW="0">
      <Flex align="center" gap="2" minW="0">
        <Icon as={LuWorkflow} aria-hidden="true" boxSize="5" color="fg.muted" flexShrink={0} />
        <Heading as="h1" fontSize="18px" fontWeight="semibold" truncate title={name} minW="0">
          {name}
        </Heading>
        {s && (
          <Switch.Root
            ms="auto"
            flexShrink={0}
            checked={!s.paused}
            disabled={!mayRun}
            title={mayRun ? undefined : needsRun}
            onCheckedChange={() => void toggle()}
          >
            <Switch.HiddenInput />
            <Switch.Control />
            <Switch.Label>{s.paused ? "Paused" : "Active"}</Switch.Label>
          </Switch.Root>
        )}
      </Flex>
      {description && (
        <Text fontSize="13px" color="fg.muted" mt="1" truncate title={description}>
          {description}
        </Text>
      )}
      {pauseError && (
        <Text role="alert" fontSize="12px" color="fg.error" mt="1">
          {pauseError}
        </Text>
      )}
      <Flex mt="3" columnGap="6" rowGap="2" wrap="wrap">
        <Fact label="Schedule">{scheduleText}</Fact>
        <Fact label="Latest run">
          {run?.createdAt ? (
            <Flex align="center" gap="1">
              <AppLink to={`/runs/${run.id}`}>
                <span title={stampUtc(timestampDate(run.createdAt))}>{stamp(timestampDate(run.createdAt))}</span>
              </AppLink>
              <StateIcon status={runStatus(run.status)[0]} />
            </Flex>
          ) : (
            none
          )}
        </Fact>
        <Fact label="Next run">
          {next ? <span title={stampUtc(timestampDate(next))}>{stamp(timestampDate(next))}</span> : s?.paused ? "Paused" : none}
        </Fact>
        <Fact label="Calendar">
          {s?.calendar ? <AppLink to={`/calendars/${encodeURIComponent(s.calendar)}`}>{s.calendar}</AppLink> : none}
        </Fact>
        <Fact label="Latest version">{latestVersion > 0 ? `v${latestVersion}` : none}</Fact>
      </Flex>
    </Box>
  );
}
