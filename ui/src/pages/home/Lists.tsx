import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Box, Button, Flex, Grid, Icon, Stack, Text } from "@chakra-ui/react";
import { useState } from "react";
import { LuCalendarClock, LuCircleCheck, LuTriangleAlert } from "react-icons/lu";

import type { ScheduledJob } from "../../gen/ajs/v1/insights_pb";
import { statusStyle } from "../../theme";
import { relativeTime, utcTitle } from "../../time";
import { StateIcon } from "../../ui/StateIcon";
import { useQuery, type Query } from "../../useQuery";
import { useClients } from "../../useSession";
import { attentionItems, reasonStatus, type Reason } from "./attention";
import { type JobCounts } from "./jobCounts";
import { panelOf, panelOfAll } from "./panel";
import { HomeCard, HomeLink } from "./parts";
import { upcomingGroups } from "./upcoming";

const pollMs = () => 30_000;
const day = 24 * 3_600_000;
const shown = 8;
const jobLink = (name: string) => `/jobs/${encodeURIComponent(name)}`;

// ReasonBadge is an outline pill in the reason's state colour, so it reads
// beside the solid StateIcon without repeating it.
function ReasonBadge({ reason }: { reason: Reason }) {
  const s = statusStyle(reasonStatus[reason]);
  return (
    <Box
      as="span"
      flexShrink={0}
      display="inline-flex"
      alignItems="center"
      rounded="full"
      px="2"
      fontSize="11px"
      fontWeight="semibold"
      lineHeight="18px"
      borderWidth="1px"
      borderColor={`state.${s.state}.solid`}
      color="fg"
      whiteSpace="nowrap"
    >
      {reason}
    </Box>
  );
}

const Count = ({ n }: { n: number }) => (
  <Text as="span" fontSize="12px" color="fg.muted" fontVariantNumeric="tabular-nums">
    {n}
  </Text>
);

export function NeedsAttention({ counts }: { counts: Query<JobCounts> }) {
  const { runs } = useClients();
  const late = useQuery("home:late", () => runs.listRuns({ late: true, createdAfter: timestampFromMs(Date.now() - day), pageSize: 20 }), { pollMs });
  const approval = useQuery("home:waiting:approval", () => runs.listRuns({ waitingForApproval: true, pageSize: 20 }), { pollMs });
  const event = useQuery("home:waiting:event", () => runs.listRuns({ waitingForEvent: true, pageSize: 20 }), { pollMs });
  const [all, setAll] = useState(false);
  const items = attentionItems({
    failedJobs: counts.data?.failedJobs ?? [],
    late: late.data?.runs ?? [],
    approval: approval.data?.runs ?? [],
    event: event.data?.runs ?? [],
  });
  const now = new Date();
  const q = panelOfAll([counts, late, approval, event]);
  return (
    <HomeCard title="Needs attention" icon={LuTriangleAlert} q={q} actions={q.ready && <Count n={items.length} />}>
      {items.length === 0 ? (
        <Flex align="center" gap="2" color="fg.muted" fontSize="13px" py="2">
          <Icon as={LuCircleCheck} aria-hidden="true" color="state.succeeded.solid" />
          <span>Nothing needs attention.</span>
        </Flex>
      ) : (
        <>
          <Stack as="ul" gap="0" listStyleType="none" m="0" p="0">
            {(all ? items : items.slice(0, shown)).map((it) => {
              const d = new Date(it.at);
              return (
                <Flex as="li" key={it.key} align="center" gap="2.5" h="36px" fontSize="13px" minW="0" borderBottomWidth="1px" borderColor="card.border" _last={{ borderBottomWidth: 0 }}>
                  <StateIcon status={reasonStatus[it.reason]} />
                  <Box minW="0" truncate title={it.job} fontWeight="medium">
                    <HomeLink to={jobLink(it.job)}>{it.job}</HomeLink>
                  </Box>
                  <ReasonBadge reason={it.reason} />
                  <Box ml="auto" flexShrink={0} fontSize="12px" fontVariantNumeric="tabular-nums" title={it.at ? utcTitle(d) : undefined}>
                    <HomeLink to={`/runs/${it.runId}`} label={`Run ${it.runId}`} muted>
                      {it.at ? relativeTime(d, now) : "—"}
                    </HomeLink>
                  </Box>
                </Flex>
              );
            })}
          </Stack>
          {items.length > shown && (
            <Button size="xs" variant="ghost" mt="2" color="link" onClick={() => setAll(!all)}>
              {all ? "Show fewer" : `View all (${items.length})`}
            </Button>
          )}
        </>
      )}
    </HomeCard>
  );
}

export function Upcoming({ q }: { q: Query<{ schedules: ScheduledJob[] }> }) {
  const groups = upcomingGroups(q.data?.schedules ?? [], new Date(), shown);
  return (
    <HomeCard
      title="Upcoming"
      icon={LuCalendarClock}
      q={panelOf(q)}
      actions={
        <Box fontSize="12px">
          <HomeLink to="/schedules">All schedules</HomeLink>
        </Box>
      }
    >
      {groups.length === 0 ? (
        <Text color="fg.muted" fontSize="13px" py="2">
          No runs scheduled in the next 7 days.
        </Text>
      ) : (
        <Stack gap="2">
          {groups.map((g) => (
            <Box key={g.label}>
              <Text fontSize="11px" fontWeight="semibold" color="fg.muted" textTransform="uppercase" letterSpacing="0.04em" mb="0.5">
                {g.label}
              </Text>
              <Stack as="ul" gap="0" listStyleType="none" m="0" p="0">
                {g.items.map((u) => (
                  <Grid
                    as="li"
                    key={`${u.job}@${u.at.getTime()}`}
                    templateColumns="44px minmax(0, 1fr) minmax(0, 1.2fr)"
                    alignItems="center"
                    gap="3"
                    h="32px"
                    fontSize="13px"
                    borderBottomWidth="1px"
                    borderColor="card.border"
                    _last={{ borderBottomWidth: 0 }}
                  >
                    <Text as="span" fontWeight="semibold" fontVariantNumeric="tabular-nums" title={utcTitle(u.at)}>
                      {u.time}
                    </Text>
                    <Box minW="0" truncate title={u.job} fontWeight="medium">
                      <HomeLink to={jobLink(u.job)}>{u.job}</HomeLink>
                    </Box>
                    <Text as="span" color="fg.muted" fontSize="12px" truncate textAlign="right" title={u.rule}>
                      {u.rule}
                    </Text>
                  </Grid>
                ))}
              </Stack>
            </Box>
          ))}
        </Stack>
      )}
    </HomeCard>
  );
}
