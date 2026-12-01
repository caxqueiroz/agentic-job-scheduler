import { Box, Button, Dialog, Flex, Input, NativeSelect, Portal, Text, chakra } from "@chakra-ui/react";
import { useState } from "react";
import { LuX } from "react-icons/lu";

import { errorMessage } from "../../api";
import type { Webhook } from "../../gen/ajs/v1/webhook_pb";
import { SecretBox } from "../../ui/SecretBox";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { dismissProps, type Stage } from "./dialogStage";

// The server's jobspec.EventNameRE.
const eventNamePattern = /^[a-z][a-z0-9_]{0,62}$/;
const eventNameHint = "Event names use lower-case letters, digits and _";
const maxJobs = 500;
const jobPageSize = 100;

type Props = {
  open: boolean;
  onClose: () => void;
  // The webhooks the table shows, to warn before one is replaced. Undefined
  // until the list has loaded; existingError is set when loading it failed.
  existing: readonly Webhook[] | undefined;
  existingError: string | null;
  // Called after a webhook was created, so the table reloads.
  onCreated: () => void;
};

// NewWebhookDialog creates a run webhook, or with an event name an event
// webhook, for a job. The new secret lives only in the dialog body's state,
// so it is gone once the dialog closes.
export function NewWebhookDialog({ open, onClose, existing, existingError, onCreated }: Props) {
  // Only the stage is lifted here, never the secret.
  const [stage, setStage] = useState<Stage>("form");
  const close = () => {
    setStage("form");
    onClose();
  };
  return (
    <Dialog.Root
      lazyMount
      unmountOnExit
      open={open}
      {...dismissProps(stage, close)}
      placement="center"
      scrollBehavior="inside"
    >
      <Portal>
        <Dialog.Backdrop />
        <Dialog.Positioner>
          <Dialog.Content maxW="lg" aria-label="New webhook">
            {/* Only while open, so the secret is dropped at once on close, not after the exit animation. */}
            {open && <NewBody onClose={close} existing={existing} existingError={existingError} onCreated={onCreated} onStage={setStage} />}
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

function NewBody({ onClose, existing, existingError, onCreated, onStage }: Omit<Props, "open"> & { onStage: (s: Stage) => void }) {
  const { jobs, webhooks } = useClients();
  const names = useQuery("admin-webhook-jobs", async () => {
    const out: string[] = [];
    let token = "";
    let partial = false;
    do {
      try {
        const res = await jobs.listJobs({ pageSize: jobPageSize, pageToken: token });
        out.push(...res.jobs.map((j) => j.name));
        token = res.nextPageToken;
      } catch (err) {
        // A failed first page is an error. A later one keeps what we have.
        if (out.length === 0) throw err;
        partial = true;
        break;
      }
    } while (token && out.length < maxJobs);
    return { names: out.slice(0, maxJobs), partial };
  });
  const [filter, setFilter] = useState("");
  const [jobName, setJobName] = useState("");
  const [eventInput, setEventInput] = useState("");
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);
  const [secret, setSecret] = useState<{ secret: string; path: string } | null>(null);

  const eventName = eventInput.trim();
  const shown = (names.data?.names ?? []).filter((n) => n.includes(filter.trim()) || n === jobName);
  const jobError = jobName === "" ? "Pick a job" : undefined;
  const eventError = eventName === "" || eventNamePattern.test(eventName) ? undefined : eventNameHint;
  const listed = existing !== undefined;
  const replaces = listed && jobName !== "" && existing.some((w) => w.jobName === jobName && w.eventName === eventName);
  const replaceWarning = eventName
    ? `${jobName} already has a webhook for event ${eventName}. Creating a new one replaces it.`
    : `${jobName} already has a run webhook. Creating a new one replaces it.`;

  const submit = async () => {
    setTouched(true);
    setServerError(null);
    if (jobError || eventError || !listed) return;
    setBusy(true);
    onStage("busy");
    let shown = false;
    try {
      const res = eventName
        ? await webhooks.createEventWebhook({ jobName, eventName })
        : await webhooks.createWebhook({ jobName });
      setSecret({ secret: res.secret, path: res.webhook?.path ?? "" });
      shown = true;
      onCreated();
    } catch (err) {
      setServerError(errorMessage(err));
    } finally {
      setBusy(false);
      onStage(shown ? "secret" : "form");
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
        <Dialog.Title>New webhook</Dialog.Title>
        <Dialog.CloseTrigger asChild>
          <Button aria-label="Close" size="xs" variant="ghost" type="button" disabled={busy}>
            <LuX />
          </Button>
        </Dialog.CloseTrigger>
      </Dialog.Header>
      <Dialog.Body>
        {secret ? (
          <Flex direction="column" gap="3">
            <Text fontSize="sm">
              Webhook created for {jobName}
              {eventName ? ` (event ${eventName})` : ""}. Send this secret in the Ajs-Webhook-Secret header when you POST to{" "}
              {secret.path}.
            </Text>
            <SecretBox label="New webhook secret" secret={secret.secret} />
          </Flex>
        ) : (
          <Flex direction="column" gap="3">
            <Box>
              <chakra.label htmlFor="webhook-job-filter" display="block" fontSize="sm" fontWeight="medium" mb="1">
                Filter jobs
              </chakra.label>
              <Input id="webhook-job-filter" size="sm" value={filter} onChange={(e) => setFilter(e.target.value)} />
            </Box>
            <Box>
              <chakra.label htmlFor="webhook-job" display="block" fontSize="sm" fontWeight="medium" mb="1">
                Job
              </chakra.label>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  id="webhook-job"
                  value={jobName}
                  onChange={(e) => setJobName(e.target.value)}
                  aria-invalid={touched && !!jobError}
                  aria-describedby={touched && jobError ? "webhook-job-error" : undefined}
                >
                  <option value="">Select a job</option>
                  {shown.map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
              {names.error && (
                <Text role="alert" fontSize="xs" color="fg.error" mt="1">
                  {names.error}
                </Text>
              )}
              {touched && jobError && (
                <Text id="webhook-job-error" role="alert" fontSize="xs" color="fg.error" mt="1">
                  {jobError}
                </Text>
              )}
            </Box>
            <Box>
              <chakra.label htmlFor="webhook-event" display="block" fontSize="sm" fontWeight="medium" mb="1">
                Event name
              </chakra.label>
              <Input
                id="webhook-event"
                size="sm"
                fontFamily="mono"
                placeholder="Leave empty for a run webhook"
                value={eventInput}
                onChange={(e) => setEventInput(e.target.value)}
                aria-invalid={!!eventError}
                aria-describedby={eventError ? "webhook-event-error" : undefined}
              />
              {eventError && (
                <Text id="webhook-event-error" role="alert" fontSize="xs" color="fg.error" mt="1">
                  {eventError}
                </Text>
              )}
            </Box>
            {names.data?.partial && (
              <Text fontSize="xs" color="fg.muted">
                Showing the first {names.data.names.length} jobs. The rest could not be loaded.
              </Text>
            )}
            {!listed && (
              <Text role={existingError ? "alert" : "status"} fontSize="sm" color={existingError ? "fg.error" : "fg.muted"} overflowWrap="anywhere">
                {existingError ?? "Checking existing webhooks…"}
              </Text>
            )}
            {replaces && (
              <Text role="status" fontSize="sm" color="fg.warning">
                {replaceWarning}
              </Text>
            )}
            {serverError && (
              <Text role="alert" color="fg.error" fontSize="sm" overflowWrap="anywhere">
                {serverError}
              </Text>
            )}
          </Flex>
        )}
      </Dialog.Body>
      <Dialog.Footer>
        <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
          {secret ? "Done" : "Cancel"}
        </Button>
        {!secret && (
          <Button type="submit" colorPalette="blue" disabled={busy || !listed} loading={busy}>
            Create webhook
          </Button>
        )}
      </Dialog.Footer>
    </form>
  );
}
