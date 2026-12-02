import { Button, Field, HStack, Stack, Text, Textarea } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useState } from "react";
import { useParams } from "react-router";

import { errorMessage, hasScope } from "../../api";
import type { JobSchedule } from "../../gen/ajs/v1/schedule_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { ErrorState } from "../../ui/States";
import { useQuery } from "../../useQuery";
import { useClients, useSession } from "../../useSession";
import { ScheduleSection } from "./ScheduleSection";

// The server limits the note to 1000 bytes, not characters.
const noteLimit = 1000;
const byteLength = (s: string) => new TextEncoder().encode(s).length;
const needsRun = "Needs a token with the run scope";

function Controls({ schedule, onDone }: { schedule: JobSchedule; onDone: () => void }) {
  const { schedules } = useClients();
  const { session } = useSession();
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const [asking, setAsking] = useState(false);
  const [note, setNote] = useState("");
  const noteBytes = byteLength(note);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const act = async (call: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    try {
      await call();
      setAsking(false);
      setNote("");
      onDone();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Stack gap="2" my="3">
      {error && <ErrorState message={error} />}
      {asking ? (
        <Stack
          as="form"
          gap="2"
          onSubmit={(e) => {
            e.preventDefault();
            if (noteBytes > noteLimit) return;
            void act(() =>
              schedules.pauseSchedule({
                jobName: schedule.jobName,
                note: note.trim(),
              }),
            );
          }}
        >
          <Field.Root maxW="lg">
            <Field.Label>Note (optional)</Field.Label>
            <Textarea value={note} rows={3} onChange={(e) => setNote(e.target.value)} />
            <Field.HelperText>{`${noteBytes} of ${noteLimit} bytes`}</Field.HelperText>
          </Field.Root>
          <HStack>
            <Button type="submit" loading={busy} disabled={noteBytes > noteLimit}>
              Pause schedule
            </Button>
            <Button variant="outline" onClick={() => setAsking(false)}>
              Cancel
            </Button>
          </HStack>
        </Stack>
      ) : schedule.paused ? (
        <Button
          alignSelf="start"
          disabled={!mayRun || busy}
          title={mayRun ? undefined : needsRun}
          onClick={() => void act(() => schedules.resumeSchedule({ jobName: schedule.jobName }))}
        >
          Resume
        </Button>
      ) : (
        <Button
          alignSelf="start"
          disabled={!mayRun}
          title={mayRun ? undefined : needsRun}
          onClick={() => setAsking(true)}
        >
          Pause
        </Button>
      )}
      {!mayRun && <Text color="fg.muted">{needsRun}</Text>}
    </Stack>
  );
}

// ScheduleTab shows the job's schedule and lets a token with the run scope
// pause and resume it. It shares the Overview's query key, so one request
// serves both.
export function ScheduleTab() {
  const name = useParams().name ?? "";
  const { schedules } = useClients();
  const q = useQuery(`schedule:${name}`, () =>
    schedules.getSchedule({ jobName: name }).then(
      (r) => r.schedule ?? null,
      (err: unknown) => {
        if (ConnectError.from(err).code === Code.NotFound) return null;
        throw err;
      },
    ),
  );
  if (q.error) return <ErrorState message={q.error} onRetry={q.reload} />;
  if (q.data === undefined)
    return (
      <Text color="fg.muted" role="status">
        Loading…
      </Text>
    );
  if (q.data === null) return <Text color="fg.muted">This job has no schedule. Add one in the job's spec.</Text>;
  return (
    <>
      <ScheduleSection schedule={q.data} />
      <Controls schedule={q.data} onDone={q.reload} />
    </>
  );
}
