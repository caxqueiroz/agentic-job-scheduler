import { Box, Button, Code, Heading, HStack, List, Text } from "@chakra-ui/react";
import { useState } from "react";
import { LuTriangleAlert } from "react-icons/lu";
import { useNavigate } from "react-router";

import { errorMessage } from "./api";
import {
  LlmSummaryStatus,
  RunTrigger,
  type Approval,
  type EventWait,
  type FailedTaskExplanation,
} from "./gen/ajs/v1/run_pb";
import { When } from "./pages/run/facts";
import { redactText } from "./redact";
import { baseTaskId, taskStatus, waitKind } from "./status";
import { AppLink } from "./ui/AppLink";
import { DataTable, type DataColumn } from "./ui/DataTable";
import { JsonView } from "./ui/JsonView";
import { ErrorState, Loading } from "./ui/States";
import { StatusBadge } from "./ui/StatusBadge";
import { useClients } from "./useSession";
import { classLabel } from "./failureClass";
import { useQuery } from "./useQuery";


function taskLink(runId: string, rowId: string): string {
  return `/runs/${runId}/tasks/${encodeURIComponent(rowId)}`;
}

type TaskHref = (rowId: string) => string;

type Waits = { approvals: readonly Approval[]; eventWaits: readonly EventWait[] };

type HistoryRow = FailedTaskExplanation["history"][number];

function historyColumns({ approvals, eventWaits }: Waits): DataColumn<HistoryRow>[] {
  return [
    { id: "attempt", header: "Attempt", cell: ({ row }) => row.original.attempt, meta: { align: "end" } },
    {
      id: "status",
      header: "Status",
      cell: ({ row: { original: a } }) => (
        <StatusBadge status={waitKind(taskStatus(a.status), baseTaskId(a.taskId), approvals, eventWaits)[0]} />
      ),
    },
    { id: "finished", header: "Finished", cell: ({ row }) => <When at={row.original.finishedAt} /> },
    { id: "error", header: "Error", cell: ({ row }) => redactText(row.original.error) },
  ];
}

function FailedTask({ href, ft, approvals, eventWaits }: { href: TaskHref; ft: FailedTaskExplanation } & Waits) {
  return (
    <Box mt="4">
      <Text>
        <strong>Failed task:</strong>{" "}
        <AppLink to={href(ft.taskRowId)} mono>
          {ft.taskRowId}
        </AppLink>{" "}
        <StatusBadge status={classLabel(ft.classification)} palette="red" icon={LuTriangleAlert} /> after {ft.attempts} attempt(s) ·{" "}
        <AppLink to={`${href(ft.taskRowId)}#logs`}>Logs</AppLink>
      </Text>
      {ft.error && (
        <Text color="fg.error" my="2">
          {ft.errorType && (
            <Text as="span" fontFamily="mono">
              {ft.errorType}:{" "}
            </Text>
          )}
          {redactText(ft.error)}
        </Text>
      )}
      <Heading as="h3" size="sm" mt="3" mb="2">
        Retry history
      </Heading>
      <DataTable
        columns={historyColumns({ approvals, eventWaits })}
        data={ft.history}
        caption="Retry history"
        empty="No attempts were recorded."
        getRowId={(a) => String(a.attempt)}
      />
      <Heading as="h3" size="sm" mt="3" mb="2">
        Last log lines
      </Heading>
      {ft.lastLogs.length === 0 ? (
        <Text color="fg.muted">No log lines were recorded for the last attempt.</Text>
      ) : (
        <Code as="pre" display="block" p="3" overflow="auto" maxH="16rem" aria-label="Last log lines">
          {ft.lastLogs.map((l) => redactText(l.message)).join("\n")}
        </Code>
      )}
      <Heading as="h3" size="sm" mt="3" mb="2">
        Inputs
      </Heading>
      {ft.inputs ? <JsonView value={ft.inputs} /> : <Text color="fg.muted">The task's inputs were not recorded.</Text>}
    </Box>
  );
}

// FailureView leads a failed or cancelled run's page: what failed, where
// and why, with the evidence and the ways to retry. showRetryRun false leaves
// the whole-run retry to the page header.
export function FailureView({
  runId,
  mayRetry,
  approvals = [],
  eventWaits = [],
  showRetryRun = true,
  taskHref,
}: { runId: string; mayRetry: boolean; showRetryRun?: boolean; taskHref?: TaskHref } & Partial<Waits>) {
  // The run page gives links that keep ?pane and the other view parameters.
  const href: TaskHref = taskHref ?? ((rowId) => taskLink(runId, rowId));
  const { runs } = useClients();
  const navigate = useNavigate();
  const res = useQuery(`explain:${runId}`, () => runs.explainFailure({ runId, includeLlmSummary: true }));
  const [retryError, setRetryError] = useState<string | null>(null);
  const [retrying, setRetrying] = useState(false);
  const e = res.data?.explanation;

  const retry = async (fromTaskId: string) => {
    setRetrying(true);
    setRetryError(null);
    try {
      const out = await runs.retryRun({ runId, fromTaskId, trigger: RunTrigger.MANUAL });
      if (out.run) {
        navigate(`/runs/${out.run.id}`);
      }
    } catch (err) {
      setRetryError(errorMessage(err));
    } finally {
      setRetrying(false);
    }
  };

  const panel = { as: "section", "aria-label": "Failure explanation", borderWidth: "1px", borderColor: "state.failed.solid", bg: "card.bg", rounded: "6px", p: "3", mb: "4" } as const;
  if (!e) {
    return (
      <Box {...panel}>
        <Heading as="h2" fontSize="15px" fontWeight="semibold" mb="2">
          Why it failed
        </Heading>
        {res.error && <ErrorState message={res.error} />}
        {res.loading && <Loading />}
      </Box>
    );
  }
  const ft = e.failedTask;
  return (
    <Box {...panel}>
      <Heading as="h2" fontSize="15px" fontWeight="semibold" mb="2">
        Why it failed <StatusBadge status={classLabel(e.classification)} palette="red" icon={LuTriangleAlert} />
      </Heading>
      <Text fontWeight="medium" mb="2">
        {redactText(e.summary)}
      </Text>
      {e.llmSummaryStatus === LlmSummaryStatus.OK && e.llmSummary && (
        <Box as="blockquote" aria-label="Model summary" borderStartWidth="3px" ps="3" my="2">
          {redactText(e.llmSummary)}{" "}
          <Text as="span" color="fg.muted">
            (written by a language model)
          </Text>
        </Box>
      )}
      {e.path.length > 1 && (
        <Text>
          <strong>Path:</strong>{" "}
          {e.path.map((t, i) => (
            <span key={t}>
              {i > 0 && " → "}
              <AppLink to={href(t)} mono>
                {t}
              </AppLink>
            </span>
          ))}
        </Text>
      )}
      {e.suggestedSteps.length > 0 && (
        <>
          <Heading as="h3" size="sm" mt="3" mb="2">
            Next steps
          </Heading>
          <List.Root aria-label="Next steps" ps="5">
            {e.suggestedSteps.map((s) => (
              <List.Item key={s}>{s}</List.Item>
            ))}
          </List.Root>
        </>
      )}
      {mayRetry && (
        <HStack gap="2" mt="3">
          {showRetryRun && (
            <Button size="sm" onClick={() => void retry("")} disabled={retrying}>
              Retry run
            </Button>
          )}
          {ft && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => void retry(ft.taskId)}
              disabled={retrying}
              title={`Run ${ft.taskId} and what follows again, reusing the outputs of the tasks before it`}
            >
              Retry from {ft.taskId}
            </Button>
          )}
        </HStack>
      )}
      {retryError && <ErrorState message={retryError} />}
      {ft && <FailedTask href={href} ft={ft} approvals={approvals} eventWaits={eventWaits} />}
      {e.otherFailedTasks.length > 0 && (
        <Text mt="3">
          <strong>Other failed tasks:</strong>{" "}
          {e.otherFailedTasks.map((o, i) => (
            <span key={o.taskRowId}>
              {i > 0 && ", "}
              <AppLink to={href(o.taskRowId)} mono>
                {o.taskRowId}
              </AppLink>{" "}
              ({classLabel(o.classification)})
            </span>
          ))}
        </Text>
      )}
    </Box>
  );
}
