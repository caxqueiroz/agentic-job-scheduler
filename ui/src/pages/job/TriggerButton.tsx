import { Button } from "@chakra-ui/react";
import { useState } from "react";
import { LuPlay } from "react-icons/lu";

import { hasScope } from "../../api";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { TriggerDialog } from "../../TriggerDialog";
import { useSession } from "../../useSession";

const needsRun = "Needs a token with the run scope";

// TriggerButton is the "▷ Trigger" action of the top bar: it opens the trigger
// dialog for the job. Without the run scope it is disabled and says why.
export function TriggerButton({ name }: { name: string }) {
  const { session } = useSession();
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button size="sm" colorPalette="blue" disabled={!mayRun} title={mayRun ? undefined : needsRun} onClick={() => setOpen(true)}>
        <LuPlay aria-hidden /> Trigger
      </Button>
      <TriggerDialog jobName={name} open={open} onClose={() => setOpen(false)} />
    </>
  );
}
