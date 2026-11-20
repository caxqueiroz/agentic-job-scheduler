import { useState } from "react";
import { Link } from "react-router";

import { errorMessage } from "./api";
import { Badge, ErrorBox, Facts } from "./components";
import { formatTime, none } from "./format";
import { ApprovalStatus, type Approval } from "./gen/ajs/v1/run_pb";
import { approvalStatus } from "./status";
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
};

// Approvals lists a run's approval steps. A waiting step gets Approve and
// Reject when the token may decide.
export function Approvals({ runId, approvals, canDecide, onDecided, linkTasks = true }: Props) {
  if (approvals.length === 0) {
    return <p className="muted">This run has no approval steps.</p>;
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
}: {
  runId: string;
  approval: Approval;
  canDecide: boolean;
  onDecided: () => void;
  linkTask: boolean;
}) {
  const { runs } = useClients();
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [label, tone] = approvalStatus(a.status);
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
    <div className="approval" aria-label={`Approval ${a.taskId}`} role="group">
      <h3>
        {linkTask ? (
          <Link to={`/runs/${runId}/tasks/${encodeURIComponent(a.taskId)}`} className="mono">
            {a.taskId}
          </Link>
        ) : (
          <span className="mono">{a.taskId}</span>
        )}{" "}
        <Badge label={label} tone={tone} />
      </h3>
      {a.message && <p className="approval-message">{a.message}</p>}
      <Facts
        items={[
          ["Requested", formatTime(a.requestedAt)],
          ["Expires", a.expiresAt ? formatTime(a.expiresAt) : "never"],
          ["On timeout", a.onTimeout || none],
          ...(decided || a.decidedBy
            ? ([
                ["Decided by", a.decidedBy || none],
                ["Decided", formatTime(a.decidedAt)],
              ] as [string, string][])
            : []),
          ...(a.comment ? ([["Comment", a.comment]] as [string, string][]) : []),
        ]}
      />
      {waiting && canDecide && (
        <div className="approval-decide">
          <label>
            Comment
            <textarea value={comment} onChange={(e) => setComment(e.target.value)} placeholder="optional" rows={2} />
          </label>
          <div className="actions">
            <button type="button" onClick={() => void decide(true)} disabled={busy}>
              Approve
            </button>
            <button type="button" className="danger" onClick={() => void decide(false)} disabled={busy}>
              Reject
            </button>
          </div>
        </div>
      )}
      {waiting && !canDecide && <p className="muted">Deciding needs a token with the approve scope.</p>}
      <ErrorBox message={error} />
    </div>
  );
}
