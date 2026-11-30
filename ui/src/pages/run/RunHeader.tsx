import { Box, Button, Flex, Heading, HStack, Text } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";
import { LuBan, LuRotateCw } from "react-icons/lu";
import { useNavigate } from "react-router";

import { errorMessage, hasScope } from "../../api";
import { durationBetween, lateText } from "../../format";
import { RunStatus, RunTrigger } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { canCancel, isTerminal, runStatus, runTrigger } from "../../status";
import { AppLink } from "../../ui/AppLink";
import { ErrorState } from "../../ui/States";
import { StatusBadge } from "../../ui/StatusBadge";
import { When } from "../../ui/When";
import { useClients, useSession } from "../../useSession";
import { FactsRow } from "./facts";
import type { RunContext } from "./runContext";
import { runRefreshMs } from "./useRun";

export const needsRun = "Needs a token with the run scope";

// RunHeader heads the run's pane, as Airflow's Dag Run header: the local
// start time and the state, the actions on the right (Cancel run while it
// runs, Retry run once it failed or was cancelled), and a row of facts.
export function RunHeader({ run, reload }: Pick<RunContext, "run" | "reload">) {
  const { runs } = useClients();
  const { session } = useSession();
  const navigate = useNavigate();
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const nowMs = Date.now();
  const [label] = runStatus(run.status);
  const late = lateText(run, nowMs);
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const showCancel = canCancel(run.status);
  const showRetry = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const scopeTitle = mayRun ? undefined : needsRun;

  const act = async (f: () => Promise<void>) => {
    setBusy(true);
    setActionError(null);
    try {
      await f();
    } catch (err) {
      setActionError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };
  const cancel = () => {
    if (!window.confirm("Cancel this run?")) {
      return;
    }
    void act(async () => {
      await runs.cancelRun({ runId: run.id });
      reload();
    });
  };
  const retry = () =>
    void act(async () => {
      const out = await runs.retryRun({ runId: run.id, trigger: RunTrigger.MANUAL });
      if (out.run) {
        navigate(`/runs/${out.run.id}`);
      }
    });

  return (
    <Box as="header" mb="3">
      <Flex align="center" justify="space-between" gap="3" wrap="wrap">
        <Heading as="h1" fontSize="18px" fontWeight="semibold" display="flex" alignItems="center" gap="2" flexWrap="wrap">
          <When at={run.startedAt ?? run.createdAt} /> <StatusBadge status={label} />
        </Heading>
        {(showCancel || showRetry) && (
          <HStack gap="2">
            {showCancel && (
              <Button size="sm" variant="outline" colorPalette="red" onClick={cancel} disabled={!mayRun || busy} title={scopeTitle}>
                <LuBan aria-hidden="true" /> Cancel run
              </Button>
            )}
            {showRetry && (
              <Button size="sm" variant="outline" onClick={retry} disabled={!mayRun || busy} title={scopeTitle}>
                <LuRotateCw aria-hidden="true" /> Retry run
              </Button>
            )}
          </HStack>
        )}
      </Flex>
      {!mayRun && (showCancel || showRetry) && (
        <Text color="fg.muted" fontSize="12px" mt="1" textAlign="end">
          {needsRun}
        </Text>
      )}
      <FactsRow
        items={[
          ["Trigger", runTrigger(run.trigger)],
          ["Started", <When at={run.startedAt} />],
          ["Finished", <When at={run.finishedAt} />],
          ["Duration", durationBetween(run.startedAt, run.finishedAt, nowMs)],
          [
            "Version",
            <AppLink to={`/jobs/${encodeURIComponent(run.jobName)}?version=${run.jobVersion}`}>v{run.jobVersion}</AppLink>,
          ],
          ...(late ? ([["Late by", late.replace(/^late by /, "")]] as [string, string][]) : []),
          ...(run.retryOfRunId
            ? ([
                [
                  "Retry of",
                  <>
                    <AppLink to={`/runs/${run.retryOfRunId}`} mono>
                      {run.retryOfRunId.slice(0, 8)}
                    </AppLink>
                    {run.retryFromTaskId && ` from ${run.retryFromTaskId}`}
                  </>,
                ],
              ] as [string, ReactNode][])
            : []),
        ]}
      />
      {!isTerminal(run.status) && (
        <Text color="fg.muted" mt="2" fontSize="12px">
          Live: refreshing every {runRefreshMs / 1000}s.
        </Text>
      )}
      {actionError && <ErrorState message={actionError} />}
    </Box>
  );
}
