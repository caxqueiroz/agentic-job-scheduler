import { Box, Button, Flex, IconButton, Text } from "@chakra-ui/react";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useState } from "react";
import { LuCopy } from "react-icons/lu";
import { useNavigate } from "react-router";

import { errorMessage, hasScope } from "../../api";
import { FailureView } from "../../FailureView";
import { durationBetween, formatTime, lateText, none } from "../../format";
import { RunStatus, RunTrigger } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { redactText } from "../../redact";
import { canCancel, isTerminal, runStatus, runTrigger } from "../../status";
import { utcTitle } from "../../time";
import { AppLink } from "../../ui/AppLink";
import { PageHeader } from "../../ui/PageHeader";
import { ErrorState } from "../../ui/States";
import { StatusBadge } from "../../ui/StatusBadge";
import { useClients, useSession } from "../../useSession";
import type { RunContext } from "./runContext";
import { runRefreshMs } from "./useRun";

const needsRun = "Needs a token with the run scope";

// When shows a time in the browser's zone, with UTC on hover.
function When({ label, at }: { label: string; at: Timestamp | undefined }) {
  return (
    <Box>
      <Text as="span" color="fg.muted">
        {label}
      </Text>{" "}
      {at ? (
        <time dateTime={timestampDate(at).toISOString()} title={utcTitle(timestampDate(at))}>
          {formatTime(at)}
        </time>
      ) : (
        <Text as="span">{none}</Text>
      )}
    </Box>
  );
}

// RunHeader is the top of every view of a run: its state, when it ran, what
// triggered it, and what can be done to it (cancel, retry, and for a failed
// run the explanation with its retry-from-task buttons).
export function RunHeader({ run, approvals, eventWaits, reload }: Pick<RunContext, "run" | "approvals" | "eventWaits" | "reload">) {
  const { runs } = useClients();
  const { session } = useSession();
  const navigate = useNavigate();
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const nowMs = Date.now();
  const [label] = runStatus(run.status);
  const late = lateText(run, nowMs);
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const failed = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const cancelOK = canCancel(run.status) && mayRun && !busy;
  const retryOK = failed && mayRun && !busy;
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
        navigate(`/runs/${out.run.id}/grid`);
      }
    });

  const copy = () => void navigator.clipboard?.writeText(run.id).catch(() => undefined);

  return (
    <Box as="section" aria-label="Run summary">
      <PageHeader
        title={
          <>
            Run{" "}
            <Text as="span" fontFamily="mono">
              {run.id.slice(0, 8)}
            </Text>{" "}
            <IconButton aria-label="Copy run ID" title="Copy run ID" size="xs" variant="ghost" onClick={copy}>
              <LuCopy />
            </IconButton>
          </>
        }
        badge={<StatusBadge status={label} late={late && late.charAt(0).toUpperCase() + late.slice(1)} />}
        actions={
          <>
            <Button colorPalette="red" variant="outline" onClick={cancel} disabled={!cancelOK} title={scopeTitle} aria-describedby={mayRun ? undefined : "run-scope-note"}>
              Cancel
            </Button>
            <Button onClick={retry} disabled={!retryOK} title={scopeTitle} aria-describedby={mayRun ? undefined : "run-scope-note"}>
              Retry run
            </Button>
          </>
        }
      >
        {!mayRun && (
          <Text id="run-scope-note" color="fg.muted" fontSize="sm" mt="2" textAlign="end">
            {needsRun}
          </Text>
        )}
        <Flex wrap="wrap" columnGap="5" rowGap="1" mt="2" fontSize="sm">
          <Box>
            <Text as="span" color="fg.muted">
              Job
            </Text>{" "}
            <AppLink to={`/jobs/${encodeURIComponent(run.jobName)}?version=${run.jobVersion}`}>
              {run.jobName} v{run.jobVersion}
            </AppLink>
          </Box>
          <Box>
            <Text as="span" color="fg.muted">
              Trigger
            </Text>{" "}
            <Text as="span">{runTrigger(run.trigger)}</Text>
          </Box>
          <When label="Created" at={run.createdAt} />
          <When label="Started" at={run.startedAt} />
          <When label="Finished" at={run.finishedAt} />
          <Box>
            <Text as="span" color="fg.muted">
              Duration
            </Text>{" "}
            <Text as="span">{durationBetween(run.startedAt, run.finishedAt, nowMs)}</Text>
          </Box>
          {run.retryOfRunId && (
            <Text>
              Retry of <AppLink to={`/runs/${run.retryOfRunId}`} mono>{run.retryOfRunId.slice(0, 8)}</AppLink>
              {run.retryFromTaskId && ` from task ${run.retryFromTaskId}`}
            </Text>
          )}
        </Flex>
        {!isTerminal(run.status) && (
          <Text color="fg.muted" mt="2" fontSize="sm">
            Live: refreshing every {runRefreshMs / 1000}s.
          </Text>
        )}
      </PageHeader>
      {actionError && <ErrorState message={actionError} />}
      {failed ? (
        <FailureView runId={run.id} mayRetry={mayRun} showRetryRun={false} approvals={approvals} eventWaits={eventWaits} />
      ) : (
        run.error && <ErrorState message={redactText(run.error)} />
      )}
    </Box>
  );
}
