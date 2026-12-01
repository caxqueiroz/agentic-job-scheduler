import { Box, Button, Flex, Input, Text, chakra } from "@chakra-ui/react";
import { useState } from "react";

import { errorMessage } from "../../api";
import { useClients } from "../../useSession";
import { useQuery } from "../../useQuery";
import { ConfirmDialog } from "../../ui/ConfirmDialog";
import { Panel } from "../../ui/Panel";
import { Section } from "../../ui/Section";
import { When } from "../../ui/When";
import type { NotificationSettings } from "../../gen/ajs/v1/notification_pb";

const alerts = [
  { key: "run_late", label: "Run late" },
  { key: "run_failed", label: "Run failed" },
  { key: "calendar_coverage_ending", label: "Calendar coverage ending" },
];

const urlPrefix = "https://hooks.slack.com/";
const labelOf = (key: string) => alerts.find((a) => a.key === key)?.label ?? key;

// SlackTab is the Slack tab of the Admin page. AdminPage renders it only for an
// admin token. The webhook URL is a secret: it lives only in the URL input's
// state, is cleared after a save, and the server never sends it back.
export function SlackTab() {
  const { notifications } = useClients();
  const settings = useQuery("notification-settings", async () => (await notifications.getNotificationSettings({})).settings ?? null);
  return (
    <Panel title="Slack alerts" q={settings}>
      {(s) => <SlackBody settings={s} reload={settings.reload} />}
    </Panel>
  );
}

function SlackBody({ settings, reload }: { settings: NotificationSettings | null; reload: () => void }) {
  const set = settings?.slackSet ?? false;
  return (
    <Flex direction="column" gap="4">
      <Status settings={settings} onChanged={reload} />
      <SlackForm key={set ? "set" : "unset"} settings={settings} onSaved={reload} />
    </Flex>
  );
}

function Status({ settings, onChanged }: { settings: NotificationSettings | null; onChanged: () => void }) {
  const { notifications } = useClients();
  const [removing, setRemoving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [test, setTest] = useState<{ ok: boolean; text: string } | null>(null);

  if (!settings?.slackSet) {
    return (
      <Text data-testid="slack-status" role="status">
        Slack alerts are off
      </Text>
    );
  }
  const sendTest = async () => {
    setTesting(true);
    setTest(null);
    try {
      const out = await notifications.sendTestNotification({});
      setTest({ ok: true, text: `Slack answered ${out.slackStatus}` });
    } catch (err) {
      setTest({ ok: false, text: errorMessage(err) });
    } finally {
      setTesting(false);
    }
  };
  return (
    <Box data-testid="slack-status">
      {/* The live region is the status line only, so the buttons and the test result are not announced with it. */}
      <Text fontWeight="medium" role="status">
        Posting to {settings.slackHost}
      </Text>
      <Flex as="ul" listStyleType="none" gap="2" my="1" wrap="wrap">
        {/* An empty saved list means every alert, as the server reads it. */}
        {(settings.events.length > 0 ? settings.events.map(labelOf) : ["All alerts"]).map((label) => (
          <chakra.li key={label} fontSize="sm" borderWidth="1px" rounded="md" px="2">
            {label}
          </chakra.li>
        ))}
      </Flex>
      <Text fontSize="sm">{settings.jobs.length > 0 ? `Only ${settings.jobs.join(", ")}` : "All jobs"}</Text>
      {settings.updatedAt && (
        <Text fontSize="sm" color="fg.muted">
          <When at={settings.updatedAt} label="Updated" />
        </Text>
      )}
      <Flex gap="2" mt="2">
        <Button size="sm" variant="outline" onClick={() => void sendTest()} loading={testing}>
          Send test
        </Button>
        <Button size="sm" variant="outline" colorPalette="red" onClick={() => setRemoving(true)}>
          Remove
        </Button>
      </Flex>
      {test && (
        <Text role={test.ok ? "status" : "alert"} fontSize="sm" mt="2" color={test.ok ? undefined : "fg.error"} overflowWrap="anywhere">
          {test.text}
        </Text>
      )}
      <ConfirmDialog
        open={removing}
        title="Remove Slack alerts?"
        body={<>Alerts stop going to Slack. You can set a new webhook later.</>}
        confirmLabel="Remove"
        onConfirm={async () => {
          await notifications.deleteSlackWebhook({});
          setTest(null);
          onChanged();
        }}
        onClose={() => setRemoving(false)}
      />
    </Box>
  );
}

function SlackForm({ settings, onSaved }: { settings: NotificationSettings | null; onSaved: () => void }) {
  const { notifications } = useClients();
  const set = settings?.slackSet ?? false;
  const [url, setUrl] = useState("");
  const [events, setEvents] = useState<string[]>(set && settings && settings.events.length > 0 ? settings.events : alerts.map((a) => a.key));
  const [jobs, setJobs] = useState<string[]>(set && settings ? settings.jobs : []);
  const [jobInput, setJobInput] = useState("");
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);

  const urlError = url === "" ? "Enter the webhook URL" : url.startsWith(urlPrefix) ? undefined : "Use a Slack incoming webhook URL (https://hooks.slack.com/…)";
  const eventsError = events.length === 0 ? "Pick at least one alert" : undefined;

  const addJob = () => {
    const name = jobInput.trim();
    if (name !== "" && !jobs.includes(name)) setJobs([...jobs, name]);
    setJobInput("");
  };

  const submit = async () => {
    setTouched(true);
    setServerError(null);
    if (urlError || eventsError) return;
    const pending = jobInput.trim();
    const sendJobs = pending !== "" && !jobs.includes(pending) ? [...jobs, pending] : jobs;
    setBusy(true);
    try {
      // Keep the alerts in their canonical order.
      await notifications.setSlackWebhook({ url, events: alerts.map((a) => a.key).filter((k) => events.includes(k)), jobs: sendJobs });
      setUrl("");
      setJobs(sendJobs);
      setJobInput("");
      setTouched(false);
      onSaved();
    } catch (err) {
      setServerError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Section title={set ? "Replace the webhook" : "Set up Slack alerts"}>
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <Flex direction="column" gap="3">
          <Box>
            <chakra.label htmlFor="slack-url" display="block" fontSize="sm" fontWeight="medium" mb="1">
              Webhook URL
            </chakra.label>
            <Input
              id="slack-url"
              type="password"
              // The URL is a secret, not a login: keep browsers and password
              // managers from saving or filling it.
              autoComplete="new-password"
              data-1p-ignore
              data-lpignore="true"
              size="sm"
              fontFamily="mono"
              value={url}
              placeholder={set ? "Saved. Enter a new URL to replace it." : "https://hooks.slack.com/services/…"}
              onChange={(e) => setUrl(e.target.value)}
              aria-invalid={touched && !!urlError}
              aria-describedby={touched && urlError ? "slack-url-error" : undefined}
            />
            {touched && urlError && (
              <Text id="slack-url-error" role="alert" fontSize="xs" color="fg.error" mt="1">
                {urlError}
              </Text>
            )}
          </Box>
          <Box as="fieldset" borderWidth="0" p="0" m="0">
            <chakra.legend fontSize="sm" fontWeight="medium" mb="1">
              Alerts
            </chakra.legend>
            {alerts.map((a) => (
              <chakra.label key={a.key} display="flex" alignItems="center" gap="2" fontSize="sm">
                <input
                  type="checkbox"
                  checked={events.includes(a.key)}
                  onChange={(e) => setEvents(e.target.checked ? [...events, a.key] : events.filter((k) => k !== a.key))}
                />
                {a.label}
              </chakra.label>
            ))}
            {touched && eventsError && (
              <Text role="alert" fontSize="xs" color="fg.error" mt="1">
                {eventsError}
              </Text>
            )}
          </Box>
          <Box>
            <chakra.label htmlFor="slack-job" display="block" fontSize="sm" fontWeight="medium" mb="1">
              Only these jobs
            </chakra.label>
            <Flex gap="2">
              <Input
                id="slack-job"
                size="sm"
                fontFamily="mono"
                value={jobInput}
                placeholder="Leave empty for every job"
                onChange={(e) => setJobInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    addJob();
                  }
                }}
              />
              <Button type="button" size="sm" variant="outline" onClick={addJob}>
                Add job
              </Button>
            </Flex>
            {jobs.length > 0 && (
              <Flex as="ul" listStyleType="none" gap="2" mt="2" wrap="wrap">
                {jobs.map((j) => (
                  <chakra.li key={j} display="flex" alignItems="center" gap="1" fontSize="sm" fontFamily="mono" borderWidth="1px" rounded="md" pl="2">
                    {j}
                    <Button type="button" size="2xs" variant="ghost" aria-label={`Remove job ${j}`} onClick={() => setJobs(jobs.filter((x) => x !== j))}>
                      ×
                    </Button>
                  </chakra.li>
                ))}
              </Flex>
            )}
          </Box>
          {serverError && (
            <Text role="alert" color="fg.error" fontSize="sm" overflowWrap="anywhere">
              {serverError}
            </Text>
          )}
          <Box>
            <Button type="submit" colorPalette="blue" size="sm" loading={busy} disabled={busy}>
              Save
            </Button>
          </Box>
        </Flex>
      </form>
    </Section>
  );
}
