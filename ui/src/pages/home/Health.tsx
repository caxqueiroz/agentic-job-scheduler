import { Box, Flex, Icon, Stack, Text } from "@chakra-ui/react";
import type { IconType } from "react-icons";
import { LuCheck, LuCircleHelp, LuHeart, LuMinus, LuTriangleAlert, LuX } from "react-icons/lu";

import { HealthState, type ComponentHealth, type WorkerHealth } from "../../gen/ajs/v1/insights_pb";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { panelOf } from "./panel";
import { HomeCard, HomeLink } from "./parts";

const healthLabels: [string, string][] = [
  ["api", "API"],
  ["postgres", "Postgres"],
  ["temporal", "Temporal"],
  ["orchestrator", "Orchestrator"],
  ["run_reconciler", "Run reconciler"],
  ["schedule_reconciler", "Schedule reconciler"],
  ["slack_sender", "Slack alerts"],
];

type HealthLook = { key: string; word: string; icon: IconType; fill: string | null };

const looks: Record<HealthState, HealthLook> = {
  [HealthState.UNSPECIFIED]: { key: "unknown", word: "Unknown", icon: LuCircleHelp, fill: null },
  [HealthState.OK]: { key: "ok", word: "OK", icon: LuCheck, fill: "state.succeeded.solid" },
  [HealthState.DEGRADED]: { key: "degraded", word: "Degraded", icon: LuTriangleAlert, fill: "state.retrying.solid" },
  [HealthState.DOWN]: { key: "down", word: "Down", icon: LuX, fill: "state.failed.solid" },
  [HealthState.UNKNOWN]: { key: "unknown", word: "Unknown", icon: LuCircleHelp, fill: null },
  [HealthState.OFF]: { key: "off", word: "Off", icon: LuMinus, fill: null },
};

const lookOf = (s: HealthState) => looks[s] ?? looks[HealthState.UNSPECIFIED];

// Dot is the state's colour; an unfilled state is an outline. The state word
// beside it carries the meaning, so colour is never the only signal.
function Dot({ fill }: { fill: string | null }) {
  return <Box as="span" aria-hidden="true" flexShrink={0} boxSize="8px" rounded="full" bg={fill ?? "transparent"} borderWidth={fill ? undefined : "1.5px"} borderColor="fg.muted" />;
}

function Row({ label, state, detail }: { label: string; state: HealthState; detail: string }) {
  const look = lookOf(state);
  return (
    <Flex as="li" data-state={look.key} align="center" gap="2.5" h="32px" fontSize="13px" minW="0" borderBottomWidth="1px" borderColor="card.border" _last={{ borderBottomWidth: 0 }}>
      <Dot fill={look.fill} />
      <Text as="span" fontWeight="medium" flexShrink={0}>
        {label}
      </Text>
      <Text as="span" color="fg.muted" fontSize="12px" truncate minW="0" flex="1" title={detail || undefined}>
        {detail}
      </Text>
      <Flex as="span" align="center" gap="1" flexShrink={0} fontSize="12px" fontWeight="semibold">
        <Icon as={look.icon} aria-hidden="true" boxSize="3.5" color={look.fill ?? "fg.muted"} />
        <span>{look.word}</span>
      </Flex>
    </Flex>
  );
}

// WorkersBar is a wide bar like Airflow's Pool Slots: the fill is the share of
// active jobs that have workers polling.
function WorkersBar({ workers: w }: { workers: WorkerHealth | undefined }) {
  const state = w?.state ?? HealthState.UNKNOWN;
  const look = lookOf(state);
  let text: string;
  if (!w || state === HealthState.UNKNOWN) {
    text = "Could not check";
  } else if (w.activeJobs === 0) {
    text = "No active jobs";
  } else {
    text = `${w.activeJobsWithWorkers} of ${w.activeJobs} jobs with workers`;
  }
  const share = w && w.activeJobs > 0 ? Math.round((w.activeJobsWithWorkers / w.activeJobs) * 100) : 0;
  const empty = !w || w.activeJobs === 0 || state === HealthState.UNKNOWN;
  return (
    <Box mt="3" title="Workers">
      {/* The words sit above the bar, in the text colour: white words on a
          partial fill would run onto the empty track. */}
      <Flex align="center" gap="1.5" mb="1" fontSize="12px" fontWeight="semibold" color="fg">
        <Icon as={look.icon} aria-hidden="true" boxSize="3.5" color={look.fill ?? "fg.muted"} />
        <span>Workers</span>
        <Box as="span" ml="auto">
          {text}
        </Box>
      </Flex>
      <Box position="relative" rounded="md" overflow="hidden" borderWidth="1px" borderColor="card.border" h="10px" bg="card.bg">
        <Box position="absolute" inset="0" w={empty ? "0%" : `${share}%`} bg={look.fill ?? "state.queued.solid"} />
      </Box>
      {w && w.jobsWithoutWorkers.length > 0 && (
        <Text fontSize="12px" mt="1.5" color="fg.muted">
          Without workers:{" "}
          {w.jobsWithoutWorkers.map((n, i) => (
            <span key={n}>
              {i > 0 && ", "}
              <HomeLink to={`/jobs/${encodeURIComponent(n)}`}>{n}</HomeLink>
            </span>
          ))}
        </Text>
      )}
    </Box>
  );
}

export function Health() {
  const { insights } = useClients();
  const q = useQuery("home:health", () => insights.getSystemHealth({}), { pollMs: () => 30_000 });
  const byName = new Map<string, ComponentHealth>((q.data?.components ?? []).map((c) => [c.component, c]));
  return (
    <HomeCard title="Health" icon={LuHeart} q={panelOf(q)}>
      <Stack as="ul" gap="0" listStyleType="none" m="0" p="0">
        {healthLabels.map(([key, label]) => {
          const c = byName.get(key);
          return <Row key={key} label={label} state={c?.state ?? HealthState.UNKNOWN} detail={c?.detail ?? ""} />;
        })}
      </Stack>
      <WorkersBar workers={q.data?.workers} />
    </HomeCard>
  );
}
