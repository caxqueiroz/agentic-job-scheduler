import { Button, Text } from "@chakra-ui/react";
import { useState } from "react";
import { LuPlay } from "react-icons/lu";
import { useNavigate } from "react-router";

import { errorMessage, hasScope } from "../../api";
import { RunTrigger } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { useClients, useSession } from "../../useSession";

const needsRun = "Needs a token with the run scope";

// TriggerButton is the "▷ Trigger" action of the top bar: it starts a run of
// the job's latest version and opens it. A job whose input schema needs inputs
// answers with an error, which is shown beside the button.
export function TriggerButton({ name }: { name: string }) {
  const { runs } = useClients();
  const { session } = useSession();
  const navigate = useNavigate();
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const start = async () => {
    setBusy(true);
    setError(null);
    try {
      const res = await runs.startRun({ jobName: name, version: 0, trigger: RunTrigger.MANUAL });
      if (res.run) navigate(`/runs/${res.run.id}`);
    } catch (err) {
      setError(`Couldn't start a run: ${errorMessage(err)}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      {error && (
        <Text role="alert" fontSize="12px" color="fg.error" maxW="64" truncate title={error}>
          {error}
        </Text>
      )}
      <Button size="sm" colorPalette="blue" loading={busy} disabled={!mayRun} title={mayRun ? undefined : needsRun} onClick={() => void start()}>
        <LuPlay aria-hidden /> Trigger
      </Button>
    </>
  );
}
