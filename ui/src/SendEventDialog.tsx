import { Box, Button, Dialog, Flex, Heading, Input, Portal, Text, Textarea, chakra } from "@chakra-ui/react";
import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { useState } from "react";
import { LuSend, LuX } from "react-icons/lu";

import { errorMessage, hasScope } from "./api";
import type { SendEventResponse } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import { useClients, useSession } from "./useSession";

const needsRun = "Needs a token with the run scope";
const namePattern = /^[a-z][a-z0-9_]{0,62}$/;
const nameHint = "Use lower-case letters, digits and _; start with a letter";
const maxBodyBytes = 64 * 1024;

type Props = {
  jobName: string;
  open: boolean;
  onClose: () => void;
  // The name the form starts with, for example the event a task waits for.
  defaultName?: string;
  // Called after the event was accepted, so the caller can reload its waits and events.
  onSent?: () => void;
};

// SendEventDialog sends a named event, with a JSON body, to the runs of a job
// that wait for it.
export function SendEventDialog({ jobName, open, onClose, defaultName, onSent }: Props) {
  return (
    <Dialog.Root
      lazyMount
      unmountOnExit
      open={open}
      onOpenChange={(e) => {
        if (!e.open) onClose();
      }}
      placement="center"
      scrollBehavior="inside"
    >
      <Portal>
        <Dialog.Backdrop />
        <Dialog.Positioner>
          <Dialog.Content maxW="lg" aria-label={`Send event – ${jobName}`}>
            <SendBody jobName={jobName} onClose={onClose} defaultName={defaultName} onSent={onSent} />
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

// parseBody checks the body text: JSON, and at most 64 KiB once compact.
function parseBody(text: string): { body?: JsonValue; error?: string } {
  if (text.trim() === "") {
    return { body: null };
  }
  let body: JsonValue;
  try {
    body = JSON.parse(text) as JsonValue;
  } catch {
    return { error: "Not valid JSON" };
  }
  if (new TextEncoder().encode(JSON.stringify(body)).length > maxBodyBytes) {
    return { error: "The body is larger than 64 KiB" };
  }
  return { body };
}

function SendBody({ jobName, onClose, defaultName, onSent }: Omit<Props, "open">) {
  const { runs } = useClients();
  const { session } = useSession();
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const [name, setName] = useState(defaultName ?? "");
  const [bodyText, setBodyText] = useState("{}");
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);
  const [sent, setSent] = useState<SendEventResponse | null>(null);

  const nameError = namePattern.test(name) ? undefined : nameHint;
  const parsed = parseBody(bodyText);
  const show = touched || name !== "";

  const submit = async () => {
    setTouched(true);
    setServerError(null);
    if (nameError || parsed.error || !mayRun) return;
    setBusy(true);
    try {
      const out = await runs.sendEvent({ jobName, name, body: fromJson(ValueSchema, parsed.body ?? null) });
      setSent(out);
      onSent?.();
    } catch (err) {
      setServerError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
      noValidate
    >
      <Dialog.Header justifyContent="space-between" gap="3">
        <Dialog.Title minW="0" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" title={`Send event – ${jobName}`}>
          Send event – {jobName}
        </Dialog.Title>
        <Dialog.CloseTrigger asChild>
          <Button aria-label="Close" size="xs" variant="ghost" type="button">
            <LuX />
          </Button>
        </Dialog.CloseTrigger>
      </Dialog.Header>
      <Dialog.Body>
        <Flex direction="column" gap="3">
          <Box>
            <chakra.label htmlFor="event-name" display="block" fontSize="sm" fontWeight="medium" mb="1">
              Event name
            </chakra.label>
            <Input
              id="event-name"
              size="sm"
              fontFamily="mono"
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                setSent(null);
              }}
              aria-invalid={show && !!nameError}
              aria-describedby={show && nameError ? "event-name-error" : undefined}
            />
            {show && nameError && (
              <Text id="event-name-error" role="alert" fontSize="xs" color="fg.error" mt="1">
                {nameError}
              </Text>
            )}
          </Box>
          <Box>
            <chakra.label htmlFor="event-body" display="block" fontSize="sm" fontWeight="medium" mb="1">
              Body (JSON)
            </chakra.label>
            <Textarea
              id="event-body"
              size="sm"
              fontFamily="mono"
              rows={6}
              value={bodyText}
              onChange={(e) => {
                setBodyText(e.target.value);
                setSent(null);
              }}
              aria-invalid={!!parsed.error}
              aria-describedby={parsed.error ? "event-body-error" : undefined}
            />
            {parsed.error && (
              <Text id="event-body-error" role="alert" fontSize="xs" color="fg.error" mt="1">
                {parsed.error}
              </Text>
            )}
          </Box>
          {serverError && (
            <Text role="alert" color="fg.error" fontSize="sm" overflowWrap="anywhere">
              {serverError}
            </Text>
          )}
          {sent && (
            <Box role="status" borderWidth="1px" rounded="md" p="3" fontSize="sm">
              <Heading as="h3" fontSize="sm" mb="1">
                Event sent
              </Heading>
              <Text>
                {sent.deliveredTo.length === 0
                  ? "No run was waiting for it."
                  : `Delivered to ${sent.deliveredTo.length} run${sent.deliveredTo.length === 1 ? "" : "s"}.`}
              </Text>
              {sent.deliveredTo.map((id) => (
                <Text key={id} fontFamily="mono" fontSize="xs" overflowWrap="anywhere">
                  {id}
                </Text>
              ))}
            </Box>
          )}
          {!mayRun && (
            <Text id="event-scope-note" color="fg.muted" fontSize="sm">
              {needsRun}
            </Text>
          )}
        </Flex>
      </Dialog.Body>
      <Dialog.Footer>
        <Button type="button" variant="outline" onClick={onClose}>
          {sent ? "Done" : "Cancel"}
        </Button>
        <Button
          type="submit"
          colorPalette="blue"
          disabled={!mayRun || busy}
          loading={busy}
          title={mayRun ? undefined : needsRun}
          aria-describedby={mayRun ? undefined : "event-scope-note"}
        >
          <LuSend /> Send event
        </Button>
      </Dialog.Footer>
    </form>
  );
}
