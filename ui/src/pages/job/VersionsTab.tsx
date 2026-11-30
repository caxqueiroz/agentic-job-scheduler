import {
  Box,
  Checkbox,
  chakra,
  HStack,
  NativeSelect,
  Stack,
  Text,
} from "@chakra-ui/react";
import { useMemo, useState } from "react";
import { useParams, useSearchParams } from "react-router";

import { Section } from "../../ui/Section";
import { ErrorState, Loading } from "../../ui/States";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { useSearchState } from "../../useSearchState";
import { type DiffRow, diffLines, formatSpec } from "./diff";
import { useJobVersion } from "./useJobVersion";
import { VersionList } from "./VersionList";

// Unchanged runs longer than this fold into "… N unchanged lines".
const foldOver = 6;
const minus = "−";

type Item = { row: DiffRow } | { skipped: number };

function fold(rows: DiffRow[]): Item[] {
  const out: Item[] = [];
  let i = 0;
  while (i < rows.length) {
    if (rows[i].kind !== "same") {
      out.push({ row: rows[i++] });
      continue;
    }
    let j = i;
    while (j < rows.length && rows[j].kind === "same") j++;
    if (j - i > foldOver) out.push({ skipped: j - i });
    else for (let k = i; k < j; k++) out.push({ row: rows[k] });
    i = j;
  }
  return out;
}

const side = (kind: DiffRow["kind"], which: "left" | "right") => {
  if (which === "left")
    return kind === "changed" || kind === "removed" ? "red" : undefined;
  return kind === "changed" || kind === "added" ? "green" : undefined;
  return undefined;
};

function Cell({ row, which }: { row: DiffRow; which: "left" | "right" }) {
  const line = row[which];
  const palette = side(row.kind, which);
  const mark = palette === "red" ? minus : palette === "green" ? "+" : "";
  const bg = palette
    ? { bg: `status.${palette}.bg`, color: `status.${palette}.fg` }
    : {};
  return (
    <>
      <Box as="td" px="1" aria-hidden="true" verticalAlign="top" {...bg}>
        {mark}
      </Box>
      <Box
        as="td"
        px="1"
        color="fg.muted"
        textAlign="end"
        verticalAlign="top"
        userSelect="none"
        {...(palette ? { bg: bg.bg } : {})}
      >
        {line?.n}
      </Box>
      <Box
        as="td"
        px="2"
        whiteSpace="pre-wrap"
        wordBreak="break-all"
        overflowWrap="anywhere"
        minW="0"
        verticalAlign="top"
        {...bg}
      >
        {mark && (
          <Text as="span" srOnly>
            {palette === "red" ? "removed " : "added "}
          </Text>
        )}
        {line?.text}
      </Box>
    </>
  );
}

function useSpecLines(
  name: string,
  n: number,
): { lines: string[] | undefined; error: string | null } {
  const { jobs } = useClients();
  // Same key as useJobVersion, so a version already shown is not fetched twice.
  const q = useQuery(`version:${name}:${n}`, () =>
    jobs.getJobVersion({ jobName: name, version: n }),
  );
  const spec = q.data?.version?.spec;
  const lines = useMemo(
    () => (spec ? formatSpec(JSON.stringify(spec)).split("\n") : undefined),
    [spec],
  );
  return { lines, error: q.error };
}

function Diff({ name, from, to }: { name: string; from: number; to: number }) {
  const a = useSpecLines(name, from);
  const b = useSpecLines(name, to);
  const [onlyChanges, setOnlyChanges] = useState(false);
  const rows = useMemo(
    () => (a.lines && b.lines ? diffLines(a.lines, b.lines) : undefined),
    [a.lines, b.lines],
  );
  const items = useMemo(
    () =>
      rows ? (onlyChanges ? fold(rows) : rows.map((row) => ({ row }))) : [],
    [rows, onlyChanges],
  );

  if (a.error || b.error)
    return <ErrorState message={(a.error ?? b.error) as string} />;
  if (!a.lines || !b.lines) return <Loading />;
  if (rows === null)
    return <Text color="fg.muted">Too large to compare here.</Text>;
  if (!rows) return <Loading />;
  const same = rows.every((r) => r.kind === "same");

  return (
    <Stack gap="2">
      <Checkbox.Root
        checked={onlyChanges}
        onCheckedChange={(e) => setOnlyChanges(e.checked === true)}
      >
        <Checkbox.HiddenInput />
        <Checkbox.Control />
        <Checkbox.Label>Show only changes</Checkbox.Label>
      </Checkbox.Root>
      {same && <Text color="fg.muted">These versions have the same spec.</Text>}
      <Box overflow="auto" maxH="70vh" borderWidth="1px" rounded="md">
        <Box
          as="table"
          fontFamily="mono"
          fontSize="sm"
          w="100%"
          css={{ borderCollapse: "collapse", tableLayout: "fixed" }}
          aria-label={`Differences between version ${from} and version ${to}`}
        >
          <colgroup>
            <col style={{ width: "2ch" }} />
            <col style={{ width: "5ch" }} />
            <col />
            <col style={{ width: "2ch" }} />
            <col style={{ width: "5ch" }} />
            <col />
          </colgroup>
          <tbody>
            {items.map((it, i) =>
              "skipped" in it ? (
                <tr key={i}>
                  <chakra.td
                    colSpan={6}
                    px="2"
                    color="fg.muted"
                    textAlign="center"
                  >
                    … {it.skipped} unchanged lines
                  </chakra.td>
                </tr>
              ) : (
                <tr key={i}>
                  <Cell row={it.row} which="left" />
                  <Cell row={it.row} which="right" />
                </tr>
              ),
            )}
          </tbody>
        </Box>
      </Box>
    </Stack>
  );
}

function Picker({
  label,
  value,
  max,
  onChange,
}: {
  label: string;
  value: number;
  max: number;
  onChange: (n: number) => void;
}) {
  return (
    <HStack>
      <chakra.label htmlFor={`pick-${label}`}>{label}</chakra.label>
      <NativeSelect.Root size="sm" w="auto">
        <NativeSelect.Field
          id={`pick-${label}`}
          value={String(value)}
          onChange={(e) => onChange(Number(e.target.value))}
        >
          {Array.from({ length: max }, (_, i) => max - i).map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </NativeSelect.Field>
        <NativeSelect.Indicator />
      </NativeSelect.Root>
    </HStack>
  );
}

function num(s: string): number {
  return Math.max(0, Math.trunc(Number(s)) || 0);
}

// VersionsTab lists a job's versions and compares any two of them side by
// side. The pair is kept in ?from=N&to=M; it defaults to the version before
// the selected one against the selected one.
export function VersionsTab() {
  const { name = "" } = useParams();
  const { selected, error } = useJobVersion(name);
  const { jobs } = useClients();
  // The newest version, whatever is selected (version 0 means the latest;
  // the key is shared with useJobVersion when nothing is selected).
  const newest = useQuery(`version:${name}:0`, () =>
    jobs.getJobVersion({ jobName: name, version: 0 }),
  );
  const [, setParams] = useSearchParams();
  const [pair, setPair] = useSearchState({ from: "", to: "" });

  if (error ?? newest.error)
    return <ErrorState message={(error ?? newest.error) as string} />;
  const latest = newest.data?.version?.version ?? 0;
  const to0 = num(pair.to) || selected || latest;
  // The version before the selected one; for version 1 there is none, so the
  // default pair is v1 against v2 rather than v1 against itself.
  const bare = !num(pair.from) && !num(pair.to) && to0 === 1 && latest >= 2;
  const to = bare ? 2 : to0;
  const from = num(pair.from) || Math.max(1, to - 1);
  const select = (n: number) =>
    setParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set("version", String(n));
      next.delete("from");
      next.delete("to");
      return next;
    });

  return (
    <Stack gap="4">
      <Section title="Versions">
        <VersionList
          name={name}
          selected={selected || latest || undefined}
          onSelect={select}
        />
      </Section>
      <Section title="Compare">
        {!newest.data ? (
          <Loading />
        ) : latest < 2 ? (
          <Text color="fg.muted">Only one version so far.</Text>
        ) : (
          <Stack gap="3">
            <HStack gap="4" wrap="wrap">
              <Picker
                label="Compare"
                value={from}
                max={latest}
                onChange={(n) => setPair({ from: String(n), to: String(to) })}
              />
              <Picker
                label="with"
                value={to}
                max={latest}
                onChange={(n) => setPair({ from: String(from), to: String(n) })}
              />
            </HStack>
            <Diff name={name} from={from} to={to} />
          </Stack>
        )}
      </Section>
    </Stack>
  );
}
