import { Box, Button, Field, Heading, HStack, Text, Textarea } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";

import { errorMessage } from "./api";
import { none } from "./format";
import { ApprovalStatus, type Approval } from "./gen/ajs/v1/run_pb";
import { approvalStatus } from "./status";
import { AppLink } from "./ui/AppLink";
import { ErrorState } from "./ui/States";
import { Facts } from "./ui/Section";
import { StatusBadge } from "./ui/StatusBadge";
import { When } from "./ui/When";
import { useClients } from "./useSession";

type Props = {
  runId: string;
  approvals: readonly Approval[];
  // The token has the approve scope.
  canDecide: boolean;
  // Called after a decision is sent; the outcome is read from GetRun.
  onDecided: () => void;
  // Link each approval to its task page.
  linkTasks?: boolean;
  // The URL of a task's page; the run page gives one that keeps ?pane and
  // the other view parameters. Without it the plain task URL is used.
  taskHref?: (rowId: string) => string;
  // When set, a token that may not decide sees Approve and Reject disabled
  // with this reason as their title, instead of a note.
  disabledReason?: string;
};

// Approvals lists a run's approval steps. A waiting step gets Approve and
// Reject when the token may decide.
export function Approvals({ runId, approvals, canDecide, onDecided, linkTasks = true, taskHref, disabledReason }: Props) {
  if (approvals.length === 0) {
    return <Text color="fg.muted">This run has no approval steps.</Text>;
  }
  return (
    <>
      {approvals.map((a) => (
        <ApprovalItem
          key={a.taskId}
          runId={runId}
          approval={a}
          canDecide={canDecide}
          onDecided={onDecided}
          linkTask={linkTasks}
          taskHref={taskHref}
          disabledReason={disabledReason}
        />
      ))}
    </>
  );
}

function ApprovalItem({
  runId,
  approval: a,
  canDecide,
  onDecided,
  linkTask,
  taskHref,
  disabledReason,
}: {
  runId: string;
  approval: Approval;
  canDecide: boolean;
  onDecided: () => void;
  linkTask: boolean;
  taskHref?: (rowId: string) => string;
  disabledReason?: string;
}) {
  const { runs } = useClients();
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [label] = approvalStatus(a.status);
  const waiting = a.status === ApprovalStatus.WAITING;

  const decide = async (approve: boolean) => {
    setBusy(true);
    setError(null);
    try {
      const req = { runId, taskId: a.taskId, comment };
      await (approve ? runs.approve(req) : runs.reject(req));
      setComment("");
      onDecided();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const decided = a.decidedAt !== undefined;
  return (
    <Box role="group" aria-label={`Approval ${a.taskId}`} _notFirst={{ mt: "4", pt: "4", borderTopWidth: "1px" }}>
      <Heading as="h3" size="sm" mb="1">
        {linkTask ? (
          <AppLink to={taskHref ? taskHref(a.taskId) : `/runs/${runId}/tasks/${encodeURIComponent(a.taskId)}`} mono>
            {a.taskId}
          </AppLink>
        ) : (
          <Text as="span" fontFamily="mono">
            {a.taskId}
          </Text>
        )}{" "}
        <StatusBadge status={label} />
      </Heading>
      {a.message && <Text mb="2">{a.message}</Text>}
      <Facts
        items={[
          ["Requested", <When at={a.requestedAt} />],
          ["Expires", a.expiresAt ? <When at={a.expiresAt} /> : "never"],
          ["On timeout", a.onTimeout || none],
          ...(decided || a.decidedBy
            ? ([
                ["Decided by", a.decidedBy || none],
                ["Decided", <When at={a.decidedAt} />],
              ] as [string, ReactNode][])
            : []),
          ...(a.comment ? ([["Comment", a.comment]] as [string, ReactNode][]) : []),
        ]}
      />
      {waiting && (canDecide || disabledReason) && (
        <Box mt="3">
          <Field.Root maxW="md" mb="2" disabled={!canDecide}>
            <Field.Label>Comment</Field.Label>
            <Textarea value={comment} onChange={(e) => setComment(e.target.value)} placeholder="optional" rows={2} />
          </Field.Root>
          <HStack gap="2">
            <Button size="sm" onClick={() => void decide(true)} disabled={busy || !canDecide} title={canDecide ? undefined : disabledReason}>
              Approve
            </Button>
            <Button
              size="sm"
              colorPalette="red"
              variant="outline"
              onClick={() => void decide(false)}
              disabled={busy || !canDecide}
              title={canDecide ? undefined : disabledReason}
            >
              Reject
            </Button>
          </HStack>
        </Box>
      )}
      {waiting && !canDecide && !disabledReason && (
        <Text color="fg.muted" mt="2">
          Deciding needs a token with the approve scope.
        </Text>
      )}
      {error && <ErrorState message={error} />}
    </Box>
  );
}
