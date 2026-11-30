import { Alert, Box, Button, Checkbox, CloseButton, Dialog, Field, Flex, Input, Portal, Text } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";

import { errorMessage } from "../../api";
import type { Weekday } from "../../gen/ajs/v1/calendar_pb";
import { Weekday as W } from "../../gen/ajs/v1/calendar_pb";
import { useClients } from "../../useSession";
import { weekdayNames, weekdays } from "./dates";

export const nameRule = /^[a-z][a-z0-9-]*$/;
const defaultWeekend: Weekday[] = [W.SATURDAY, W.SUNDAY];

type ShellProps = { title: string; onClose: () => void; children: ReactNode; footer: ReactNode };

// Shell is a modal dialog with a title, a body and a footer of buttons.
function Shell({ title, onClose, children, footer }: ShellProps) {
  return (
    <Dialog.Root open onOpenChange={(e) => !e.open && onClose()} lazyMount unmountOnExit>
      <Portal>
        <Dialog.Backdrop />
        <Dialog.Positioner>
          <Dialog.Content>
            <Dialog.Header>
              <Dialog.Title>{title}</Dialog.Title>
            </Dialog.Header>
            <Dialog.Body>{children}</Dialog.Body>
            <Dialog.Footer>{footer}</Dialog.Footer>
            <Dialog.CloseTrigger asChild>
              <CloseButton size="sm" />
            </Dialog.CloseTrigger>
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

function WeekendPicker({ value, onChange }: { value: Weekday[]; onChange: (v: Weekday[]) => void }) {
  return (
    <Box as="fieldset" borderWidth="0" p="0" m="0">
      <Text as="legend" fontSize="14px" fontWeight="medium" mb="2">
        Weekend days
      </Text>
      <Flex wrap="wrap" gap="3">
        {weekdays.map((d) => (
          <Checkbox.Root
            key={d}
            checked={value.includes(d)}
            onCheckedChange={(e) => onChange(weekdays.filter((x) => (x === d ? e.checked === true : value.includes(x))))}
          >
            <Checkbox.HiddenInput />
            <Checkbox.Control />
            <Checkbox.Label>{weekdayNames[d]}</Checkbox.Label>
          </Checkbox.Root>
        ))}
      </Flex>
    </Box>
  );
}

function Problem({ message }: { message: string | null }) {
  if (!message) return null;
  return (
    <Alert.Root status="error" role="alert" mt="3">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Description>{message}</Alert.Description>
      </Alert.Content>
    </Alert.Root>
  );
}

// CreateCalendarDialog asks for a name and the weekend days (Saturday and
// Sunday to start with) and creates the calendar.
export function CreateCalendarDialog({ onClose, onDone }: { onClose: () => void; onDone: (name: string) => void }) {
  const { calendars } = useClients();
  const [name, setName] = useState("");
  const [weekend, setWeekend] = useState<Weekday[]>(defaultWeekend);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    if (!nameRule.test(name)) {
      setError("Use lower-case letters, digits and hyphens, starting with a letter.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await calendars.createCalendar({ name, weekendDays: weekend });
      onDone(name);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };
  return (
    <Shell
      title="New calendar"
      onClose={onClose}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button loading={busy} onClick={() => void submit()}>
            Create
          </Button>
        </>
      }
    >
      <Field.Root mb="4">
        <Field.Label>Name</Field.Label>
        <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="br" autoComplete="off" />
        <Field.HelperText>Lower-case letters, digits and hyphens.</Field.HelperText>
      </Field.Root>
      <WeekendPicker value={weekend} onChange={setWeekend} />
      <Problem message={error} />
    </Shell>
  );
}

// EditWeekendDialog changes a calendar's weekend days.
export function EditWeekendDialog({
  name,
  current,
  onClose,
  onDone,
}: {
  name: string;
  current: readonly Weekday[];
  onClose: () => void;
  onDone: () => void;
}) {
  const { calendars } = useClients();
  const [weekend, setWeekend] = useState<Weekday[]>([...current]);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setBusy(true);
    setError(null);
    try {
      await calendars.updateCalendar({ name, weekendDays: weekend });
      onDone();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };
  return (
    <Shell
      title={`Edit weekend of ${name}`}
      onClose={onClose}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button loading={busy} onClick={() => void submit()}>
            Save
          </Button>
        </>
      }
    >
      <WeekendPicker value={weekend} onChange={setWeekend} />
      <Problem message={error} />
    </Shell>
  );
}

// DeleteCalendarDialog confirms, then deletes. The server refuses while jobs
// use the calendar; its message is shown.
export function DeleteCalendarDialog({ name, onClose, onDone }: { name: string; onClose: () => void; onDone: () => void }) {
  const { calendars } = useClients();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setBusy(true);
    setError(null);
    try {
      await calendars.deleteCalendar({ name });
      onDone();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };
  return (
    <Shell
      title={`Delete ${name}?`}
      onClose={onClose}
      footer={
        <>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button colorPalette="red" loading={busy} onClick={() => void submit()}>
            Delete calendar
          </Button>
        </>
      }
    >
      <Text>This deletes the calendar and all of its holidays. It cannot be undone.</Text>
      <Problem message={error} />
    </Shell>
  );
}
