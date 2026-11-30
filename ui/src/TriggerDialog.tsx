import { Box, Button, Dialog, Flex, Heading, Input, Portal, Text, Textarea, chakra } from "@chakra-ui/react";
import type { JsonObject } from "@bufbuild/protobuf";
import { useMemo, useState, type ReactNode } from "react";
import { LuChevronRight, LuPlay, LuX } from "react-icons/lu";
import { useNavigate } from "react-router";

import { errorMessage, hasScope } from "./api";
import { RunTrigger } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import { EXTRA_KEY, fieldsFromSchema, initialValues, inputsFromValues, type Field, type FormValues } from "./schemaForm";
import { useQuery } from "./useQuery";
import { useClients, useSession } from "./useSession";

const needsRun = "Needs a token with the run scope";

type Props = { jobName: string; open: boolean; onClose: () => void };

// TriggerDialog starts a manual run, in the style of Airflow's "Trigger Dag"
// dialog: a mode card, the inputs built from the job's input schema, and
// collapsed advanced options (the version).
export function TriggerDialog({ jobName, open, onClose }: Props) {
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
          <Dialog.Content maxW="lg" aria-label={`Trigger job – ${jobName}`}>
            <TriggerBody jobName={jobName} onClose={onClose} />
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

function TriggerBody({ jobName, onClose }: Omit<Props, "open">) {
  const { jobs, runs } = useClients();
  const { session } = useSession();
  const navigate = useNavigate();
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);

  const versions = useQuery(`trigger-versions:${jobName}`, async () => (await jobs.listJobVersions({ jobName, pageSize: 50 })).versions);
  const [version, setVersion] = useState(0); // 0 is the latest
  const [advanced, setAdvanced] = useState(false);
  const [values, setValues] = useState<FormValues>({});
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);

  const selected = versions.data?.find((v) => (version === 0 ? true : v.version === version));
  const schema = selected?.spec?.inputSchema ?? selected?.spec?.input_schema;
  const { fields, extraJson } = useMemo(
    () => fieldsFromSchema(schema && typeof schema === "object" && !Array.isArray(schema) ? (schema as JsonObject) : undefined),
    [schema],
  );
  // The form restarts from the defaults when the version (and so the schema)
  // changes.
  const [formKey, setFormKey] = useState("");
  const key = `${version}:${selected?.version ?? ""}`;
  if (selected && key !== formKey) {
    setFormKey(key);
    setValues(initialValues(fields));
    setTouched(false);
  }

  const { inputs, errors } = inputsFromValues(fields, values);
  const invalid = Object.keys(errors).length > 0;
  const set = (name: string, v: string | boolean) => setValues((cur) => ({ ...cur, [name]: v }));

  const submit = async () => {
    setTouched(true);
    setServerError(null);
    if (invalid || !mayRun) return;
    setBusy(true);
    try {
      const out = await runs.startRun({ jobName, version, inputs, trigger: RunTrigger.MANUAL });
      if (out.run) {
        onClose();
        navigate(`/runs/${out.run.id}`);
      }
    } catch (err) {
      setServerError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const latest = versions.data?.[0]?.version;
  const ready = versions.data !== undefined;
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
      noValidate
    >
      <Dialog.Header justifyContent="space-between" gap="3">
        <Dialog.Title minW="0" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" title={`Trigger job – ${jobName}`}>
          Trigger job – {jobName}
        </Dialog.Title>
        <Dialog.CloseTrigger asChild>
          <Button aria-label="Close" size="xs" variant="ghost" type="button">
            <LuX />
          </Button>
        </Dialog.CloseTrigger>
      </Dialog.Header>
      <Dialog.Body>
        <Flex direction="column" gap="4">
          <Box role="radiogroup" aria-label="Run mode">
            <chakra.label
              display="block"
              borderWidth="2px"
              borderColor="brand.solid"
              rounded="md"
              p="3"
              cursor="default"
              bg="brand.subtle"
            >
              <Flex gap="2" align="center">
                <input type="radio" name="mode" checked readOnly aria-label="Single run" />
                <Text fontWeight="semibold">Single run</Text>
              </Flex>
              <Text fontSize="sm" color="fg.muted" ms="6">
                Start one run of this job
              </Text>
            </chakra.label>
          </Box>

          <Box as="section" aria-label="Inputs">
            <Heading as="h3" fontSize="sm" mb="2">
              Inputs
            </Heading>
            {versions.error && (
              <Text role="alert" color="fg.error" fontSize="sm">
                {versions.error}
              </Text>
            )}
            {!ready && !versions.error && <Text color="fg.muted" fontSize="sm">Loading the input form…</Text>}
            {ready && fields.length === 0 && !extraJson && (
              <Text color="fg.muted" fontSize="sm">
                This job takes no inputs.
              </Text>
            )}
            <Flex direction="column" gap="3">
              {fields.map((f) => (
                <FieldInput key={f.name} field={f} value={values[f.name]} error={touched ? errors[f.name] : undefined} onChange={(v) => set(f.name, v)} />
              ))}
              {extraJson && (
                <Row id="field-extra" label="Other inputs (JSON)" error={touched ? errors[EXTRA_KEY] : undefined} description="Extra properties, as one JSON object.">
                  <Textarea
                    id="field-extra"
                    fontFamily="mono"
                    fontSize="sm"
                    rows={3}
                    value={typeof values[EXTRA_KEY] === "string" ? (values[EXTRA_KEY] as string) : ""}
                    onChange={(e) => set(EXTRA_KEY, e.target.value)}
                    aria-invalid={touched && !!errors[EXTRA_KEY]}
                  />
                </Row>
              )}
            </Flex>
          </Box>

          <Box>
            <Button
              type="button"
              variant="plain"
              size="sm"
              px="0"
              aria-expanded={advanced}
              aria-controls="trigger-advanced"
              onClick={() => setAdvanced((a) => !a)}
            >
              <LuChevronRight style={{ transform: advanced ? "rotate(90deg)" : undefined }} />
              Advanced options
            </Button>
            {advanced && (
              <Box id="trigger-advanced" mt="2">
                <Row id="field-version" label="Version">
                  <chakra.select
                    id="field-version"
                    value={version}
                    onChange={(e) => setVersion(Number(e.target.value))}
                    borderWidth="1px"
                    rounded="md"
                    px="2"
                    h="9"
                    w="full"
                    bg="bg"
                  >
                    <option value={0}>{latest === undefined ? "Latest" : `Latest (v${latest})`}</option>
                    {(versions.data ?? []).map((v) => (
                      <option key={v.version} value={v.version}>
                        v{v.version}
                      </option>
                    ))}
                  </chakra.select>
                </Row>
              </Box>
            )}
          </Box>

          {serverError && (
            <Text role="alert" color="fg.error" fontSize="sm" overflowWrap="anywhere">
              {serverError}
            </Text>
          )}
          {!mayRun && (
            <Text id="trigger-scope-note" color="fg.muted" fontSize="sm">
              {needsRun}
            </Text>
          )}
        </Flex>
      </Dialog.Body>
      <Dialog.Footer>
        <Button
          type="submit"
          colorPalette="blue"
          disabled={!mayRun || busy || !ready}
          loading={busy}
          title={mayRun ? undefined : needsRun}
          aria-describedby={mayRun ? undefined : "trigger-scope-note"}
        >
          <LuPlay /> Trigger
        </Button>
      </Dialog.Footer>
    </form>
  );
}

function Row({ id, label, description, error, children }: { id: string; label: string; description?: string; error?: string; children: ReactNode }) {
  return (
    <Box>
      <chakra.label htmlFor={id} display="block" fontSize="sm" fontWeight="medium" mb="1">
        {label}
      </chakra.label>
      {children}
      {description && (
        <Text id={`${id}-help`} fontSize="xs" color="fg.muted" mt="1">
          {description}
        </Text>
      )}
      {error && (
        <Text id={`${id}-error`} role="alert" fontSize="xs" color="fg.error" mt="1">
          {error}
        </Text>
      )}
    </Box>
  );
}

const inputTypes = { date: "date", "date-time": "text", email: "email", uri: "url" } as const;

function FieldInput({ field: f, value, error, onChange }: { field: Field; value: string | boolean | undefined; error?: string; onChange: (v: string | boolean) => void }) {
  const id = `field-${f.name}`;
  const label = f.required ? `${f.label} *` : f.label;
  const str = typeof value === "string" ? value : "";
  const common = { id, "aria-invalid": !!error, "aria-describedby": f.description ? `${id}-help` : undefined } as const;
  let input: ReactNode;
  switch (f.kind) {
    case "boolean":
      input = <input {...common} type="checkbox" role="switch" checked={value === true} onChange={(e) => onChange(e.target.checked)} />;
      break;
    case "text":
      input = f.enum ? (
        <chakra.select {...common} value={str} onChange={(e) => onChange(e.target.value)} borderWidth="1px" rounded="md" px="2" h="9" w="full" bg="bg">
          <option value="">{f.required ? "Choose…" : "(none)"}</option>
          {f.enum.map((o) => (
            <option key={o} value={o}>
              {o}
            </option>
          ))}
        </chakra.select>
      ) : (
        <Input {...common} size="sm" type={f.format ? inputTypes[f.format] : "text"} placeholder={f.format === "date-time" ? "2026-01-02T09:00:00Z" : undefined} value={str} onChange={(e) => onChange(e.target.value)} />
      );
      break;
    case "number":
      input = <Input {...common} size="sm" inputMode="decimal" value={str} onChange={(e) => onChange(e.target.value)} />;
      break;
    case "list":
      input = <Textarea {...common} size="sm" rows={3} value={str} onChange={(e) => onChange(e.target.value)} />;
      break;
    case "json":
      input = <Textarea {...common} size="sm" fontFamily="mono" rows={3} value={str} onChange={(e) => onChange(e.target.value)} />;
      break;
  }
  const hint = f.kind === "list" ? "One item per line." : f.kind === "json" ? "JSON." : undefined;
  return (
    <Row id={id} label={label} description={f.description ?? hint} error={error}>
      {input}
    </Row>
  );
}
