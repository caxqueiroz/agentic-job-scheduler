import { Box, Button, chakra, Flex, Icon, Input, Menu, Portal } from "@chakra-ui/react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { LuCheck, LuChevronDown, LuSearch, LuTriangleAlert } from "react-icons/lu";

import { classLabel, failureClasses } from "../failureClass";
import { filterableRunStatuses, filterableRunTriggers, runStatus, runTrigger } from "../status";
import { StateIcon } from "../ui/StateIcon";
import { triggerIcons } from "./runsFilters";
import { ranges, type Filters, type RangeKey, noFilters, isFiltered } from "./runsFilters";

const triggerButton = {
  size: "xs",
  variant: "outline",
  fontWeight: "normal",
  h: "8",
  px: "3",
} as const;

function MultiMenu<T extends number>({
  label,
  options,
  selected,
  onChange,
  name,
  icon,
}: {
  label: string;
  options: readonly T[];
  selected: readonly T[];
  onChange: (next: T[]) => void;
  name: (v: T) => string;
  icon: (v: T) => ReactNode;
}) {
  return (
    <Menu.Root closeOnSelect={false}>
      <Menu.Trigger asChild>
        <Button {...triggerButton}>
          {selected.length > 0 ? `${label} · ${selected.length}` : label}
          <LuChevronDown aria-hidden />
        </Button>
      </Menu.Trigger>
      <Portal>
        <Menu.Positioner>
          <Menu.Content minW="44">
            {options.map((o) => (
              <Menu.CheckboxItem
                key={o}
                value={name(o)}
                checked={selected.includes(o)}
                onCheckedChange={(on) => onChange(on ? [...selected, o] : selected.filter((x) => x !== o))}
              >
                <Flex align="center" gap="2" flex="1">
                  {icon(o)}
                  {name(o)}
                </Flex>
                <Menu.ItemIndicator />
              </Menu.CheckboxItem>
            ))}
          </Menu.Content>
        </Menu.Positioner>
      </Portal>
    </Menu.Root>
  );
}

function RangeMenu({ filters, custom, onPick }: { filters: Filters; custom: boolean; onPick: (v: RangeKey | "all" | "custom") => void }) {
  const current = ranges.find((r) => r.key === filters.range);
  const label = custom ? "Custom" : (current?.label ?? "All time");
  return (
    <Menu.Root onSelect={(d) => onPick(d.value as RangeKey | "all" | "custom")}>
      <Menu.Trigger asChild>
        <Button {...triggerButton} aria-label={`Time range: ${label}`}>
          {label}
          <LuChevronDown aria-hidden />
        </Button>
      </Menu.Trigger>
      <Portal>
        <Menu.Positioner>
          <Menu.Content minW="44">
            {ranges.map((r) => (
              <Menu.Item key={r.key} value={r.key}>
                {r.label}
                {r.key === filters.range && !custom && <LuCheck aria-hidden />}
              </Menu.Item>
            ))}
            <Menu.Item value="all">All time</Menu.Item>
            <Menu.Item value="custom">Custom…</Menu.Item>
          </Menu.Content>
        </Menu.Positioner>
      </Portal>
    </Menu.Root>
  );
}

const debounceMs = 300;

// RunsToolbar is the filter bar above the list. Every control applies at
// once; the job search waits debounceMs after the last key.
export function RunsToolbar({
  filters,
  hideJob,
  onChange,
}: {
  filters: Filters;
  hideJob: boolean;
  onChange: (f: Filters) => void;
}) {
  const [job, setJob] = useState(filters.job);
  const [customOpen, setCustomOpen] = useState(false);
  const latest = useRef({ filters, onChange });
  useEffect(() => {
    latest.current = { filters, onChange };
  });
  // Follow the URL when something else changed it (Clear filters, Back).
  const applied = useRef(filters.job);
  useEffect(() => {
    if (filters.job !== applied.current) {
      applied.current = filters.job;
      setJob(filters.job);
    }
  }, [filters.job]);
  useEffect(() => {
    if (job === applied.current) return;
    const t = setTimeout(() => {
      applied.current = job;
      latest.current.onChange({ ...latest.current.filters, job });
    }, debounceMs);
    return () => clearTimeout(t);
  }, [job]);

  const custom = customOpen || filters.after !== "" || filters.before !== "";
  const pickRange = (v: RangeKey | "all" | "custom") => {
    if (v === "custom") {
      setCustomOpen(true);
      onChange({ ...filters, range: "" });
      return;
    }
    setCustomOpen(false);
    onChange({ ...filters, range: v === "all" ? "" : v, after: "", before: "" });
  };
  return (
    <Box mb="3" role="search" aria-label="Filter runs">
      <Flex gap="2" wrap="wrap" align="center">
        {!hideJob && (
          <Box position="relative" w="56">
            <Icon as={LuSearch} aria-hidden position="absolute" left="2.5" top="50%" transform="translateY(-50%)" color="fg.muted" />
            <Input
              type="search"
              size="sm"
              ps="8"
              h="8"
              aria-label="Filter by job"
              placeholder="Filter by job"
              value={job}
              onChange={(e) => setJob(e.target.value)}
            />
          </Box>
        )}
        <MultiMenu
          label="State"
          options={filterableRunStatuses}
          selected={filters.statuses}
          onChange={(statuses) => onChange({ ...filters, statuses })}
          name={(s) => runStatus(s)[0]}
          icon={(s) => <StateIcon status={runStatus(s)[0]} />}
        />
        <MultiMenu
          label="Trigger"
          options={filterableRunTriggers}
          selected={filters.triggers}
          onChange={(triggers) => onChange({ ...filters, triggers })}
          name={runTrigger}
          icon={(t) => <Icon as={triggerIcons[t]} aria-hidden color="fg.muted" />}
        />
        <MultiMenu
          label="Cause"
          options={failureClasses}
          selected={filters.classes}
          onChange={(classes) => onChange({ ...filters, classes })}
          name={classLabel}
          icon={() => <Icon as={LuTriangleAlert} aria-hidden color="fg.muted" />}
        />
        <RangeMenu filters={filters} custom={custom} onPick={pickRange} />
        <Button
          {...triggerButton}
          rounded="full"
          aria-pressed={filters.late}
          onClick={() => onChange({ ...filters, late: !filters.late })}
          bg={filters.late ? "brand.solid" : undefined}
          color={filters.late ? "white" : undefined}
          borderColor={filters.late ? "brand.solid" : undefined}
          _hover={filters.late ? { bg: "brand.solid" } : undefined}
        >
          Late
        </Button>
        {isFiltered(filters, hideJob) && (
          <chakra.button
            type="button"
            color="link"
            fontSize="13px"
            cursor="pointer"
            _hover={{ textDecoration: "underline" }}
            onClick={() => {
              setCustomOpen(false);
              onChange({ ...noFilters, job: hideJob ? filters.job : "" });
            }}
          >
            Clear filters
          </chakra.button>
        )}
      </Flex>
      {custom && (
        <Flex gap="3" wrap="wrap" mt="2">
          <Input
            type="datetime-local"
            size="sm"
            w="56"
            aria-label="Created after"
            value={filters.after}
            onChange={(e) => onChange({ ...filters, range: "", after: e.target.value })}
          />
          <Input
            type="datetime-local"
            size="sm"
            w="56"
            aria-label="Created before"
            value={filters.before}
            onChange={(e) => onChange({ ...filters, range: "", before: e.target.value })}
          />
        </Flex>
      )}
    </Box>
  );
}
