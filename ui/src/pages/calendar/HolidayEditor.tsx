import { create } from "@bufbuild/protobuf";
import { Alert, Box, Button, Flex, Heading, IconButton, Input, Table, Text, Textarea } from "@chakra-ui/react";
import { useState } from "react";
import { LuPlus, LuTrash2 } from "react-icons/lu";

import { errorMessage } from "../../api";
import { HolidaySchema } from "../../gen/ajs/v1/calendar_pb";
import { useClients } from "../../useSession";
import { checkRow, maxHolidays, parsePasted, sortRows, throughFor, type HolidayRow } from "./holidays";

type Props = {
  name: string;
  year: number;
  // The calendar's holidays of year, and its holidays_through.
  initial: readonly HolidayRow[];
  through: string;
  onClose: () => void;
  onSaved: () => void;
};

// HolidayEditor edits one year's holidays: add, delete and edit rows, paste
// lines, then replace the year with SetHolidays.
export function HolidayEditor({ name, year, initial, through, onClose, onSaved }: Props) {
  const { calendars } = useClients();
  const [rows, setRows] = useState<HolidayRow[]>(() => initial.map((h) => ({ date: h.date, name: h.name })));
  const [pasting, setPasting] = useState(false);
  const [text, setText] = useState("");
  const [pasteError, setPasteError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const edit = (i: number, patch: Partial<HolidayRow>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));

  const addPasted = () => {
    const parsed = parsePasted(text, year);
    if ("error" in parsed) {
      setPasteError(parsed.error);
      return;
    }
    const byDate = new Map(rows.map((r) => [r.date, r]));
    for (const r of parsed.rows) byDate.set(r.date, r);
    setRows(sortRows([...byDate.values()]));
    setText("");
    setPasteError(null);
    setPasting(false);
  };

  const save = async () => {
    const filled = rows.filter((r) => r.date.trim() !== "" || r.name.trim() !== "");
    for (const r of filled) {
      const problem = checkRow(r, year);
      if (problem) {
        setError(problem);
        return;
      }
    }
    const dates = new Set<string>();
    for (const r of filled) {
      if (dates.has(r.date)) {
        setError(`${r.date} appears twice.`);
        return;
      }
      dates.add(r.date);
    }
    if (filled.length > maxHolidays) {
      setError(`At most ${maxHolidays} holidays.`);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await calendars.setHolidays({
        name,
        from: `${year}-01-01`,
        to: `${year}-12-31`,
        holidays: sortRows(filled).map((r) => create(HolidaySchema, { date: r.date, name: r.name.trim() })),
        holidaysThrough: throughFor(year, through),
      });
      onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Box as="section" role="region" aria-label="Edit holidays" bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" p="3" mb="4">
      <Flex align="center" justify="space-between" gap="2" wrap="wrap" mb="2">
        <Heading as="h2" fontSize="15px" fontWeight="semibold">
          Edit holidays of {year}
        </Heading>
        <Flex gap="2">
          <Button size="sm" variant="outline" onClick={() => setPasting((p) => !p)}>
            Paste
          </Button>
          <Button size="sm" variant="outline" onClick={() => setRows((rs) => [...rs, { date: "", name: "" }])}>
            <LuPlus aria-hidden /> Add row
          </Button>
        </Flex>
      </Flex>
      {pasting && (
        <Box mb="3">
          <Text fontSize="13px" color="fg.muted" mb="1">
            One holiday per line: date, then name.
          </Text>
          <Textarea
            aria-label="Paste holidays"
            rows={4}
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={`${year}-01-01, New Year's Day`}
            fontFamily="mono"
            fontSize="13px"
          />
          {pasteError && (
            <Text role="alert" color="state.failed.solid" fontSize="13px" mt="1">
              {pasteError}
            </Text>
          )}
          <Button size="sm" mt="2" onClick={addPasted}>
            Add pasted lines
          </Button>
        </Box>
      )}
      {rows.length === 0 ? (
        <Text color="fg.muted" fontSize="13px" my="2">
          No holidays in {year} yet. Add a row or paste lines.
        </Text>
      ) : (
        <Table.ScrollArea borderWidth="1px" rounded="md" mb="3">
          <Table.Root size="sm" aria-label={`Holidays to save for ${year}`}>
            <Table.Body>
              {rows.map((r, i) => (
                <Table.Row key={i}>
                  <Table.Cell w="40">
                    <Input
                      size="sm"
                      aria-label={`Date of row ${i + 1}`}
                      value={r.date}
                      placeholder={`${year}-MM-DD`}
                      onChange={(e) => edit(i, { date: e.target.value })}
                    />
                  </Table.Cell>
                  <Table.Cell>
                    <Input size="sm" aria-label={`Name of row ${i + 1}`} value={r.name} onChange={(e) => edit(i, { name: e.target.value })} />
                  </Table.Cell>
                  <Table.Cell w="10">
                    <IconButton
                      size="xs"
                      variant="ghost"
                      aria-label={`Delete row ${i + 1}`}
                      onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))}
                    >
                      <LuTrash2 />
                    </IconButton>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Root>
        </Table.ScrollArea>
      )}
      {error && (
        <Alert.Root status="error" role="alert" mb="3">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{error}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      )}
      <Flex gap="2">
        <Button size="sm" loading={busy} onClick={() => void save()}>
          Save holidays
        </Button>
        <Button size="sm" variant="outline" onClick={onClose}>
          Cancel
        </Button>
      </Flex>
      <Text fontSize="12px" color="fg.muted" mt="2">
        Replaces {year}-01-01 to {year}-12-31. Holidays will be complete through {throughFor(year, through)}.
      </Text>
    </Box>
  );
}
