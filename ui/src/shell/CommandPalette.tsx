import { Box, Dialog, Portal, Text } from "@chakra-ui/react";
import { Command } from "cmdk";
import { useState } from "react";
import { useNavigate } from "react-router";

import { hasScope } from "../api";
import { Scope } from "../gen/ajs/v1/token_pb";
import type { Job } from "../gen/ajs/v1/job_pb";
import { useClients, useSession } from "../useSession";
import { useQuery } from "../useQuery";

type Props = { open: boolean; onOpenChange: (open: boolean) => void };

const pages = [
  { label: "Home", to: "/" },
  { label: "Jobs", to: "/jobs" },
  { label: "Runs", to: "/runs" },
  { label: "Schedules", to: "/schedules" },
  { label: "Insights", to: "/insights" },
  { label: "Calendars", to: "/calendars" },
];

// Only an admin token sees these; the Admin page needs scope ADMIN.
const adminPages = [
  { label: "Admin", to: "/admin" },
  { label: "Admin: Tokens", to: "/admin/tokens" },
  { label: "Admin: Webhooks", to: "/admin/webhooks" },
  { label: "Admin: Slack", to: "/admin/slack" },
  { label: "Admin: About", to: "/admin/about" },
];

const uuidPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// CommandPalette is the ⌘K dialog: pages, jobs, and a run opened by its full
// id. The body mounts only while open, so the jobs load when it opens.
export function CommandPalette({ open, onOpenChange }: Props) {
  return (
    <Dialog.Root
      lazyMount
      unmountOnExit
      open={open}
      onOpenChange={(e) => onOpenChange(e.open)}
      placement="top"
      aria-label="Search"
    >
      <Portal>
        <Dialog.Backdrop />
        <Dialog.Positioner>
          <Dialog.Content>
            <Dialog.Body p="2">
              <PaletteBody onDone={() => onOpenChange(false)} />
            </Dialog.Body>
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

// listAllJobs follows the page tokens, so every job name is searchable.
async function listAllJobs(
  list: (pageToken: string) => Promise<{ jobs: Job[]; nextPageToken: string }>,
): Promise<Job[]> {
  const all: Job[] = [];
  let token = "";
  do {
    const res = await list(token);
    all.push(...res.jobs);
    token = res.nextPageToken;
  } while (token);
  return all;
}

// listStyle styles cmdk's items and group headings with semantic tokens, so
// both themes are covered. The selected item is the one Enter picks: it gets
// a fill and an outline, so it does not rely on colour alone.
const listStyle = {
  "& [cmdk-group-heading]": {
    px: "2",
    py: "1",
    fontSize: "xs",
    fontWeight: "semibold",
    color: "fg.muted",
  },
  "& [cmdk-item]": {
    px: "2",
    py: "1.5",
    borderRadius: "md",
    cursor: "pointer",
    color: "fg",
  },
  "& [cmdk-item][data-selected=true]": {
    bg: "bg.emphasized",
    color: "fg",
    outlineWidth: "2px",
    outlineStyle: "solid",
    outlineColor: "colorPalette.focusRing",
    outlineOffset: "-2px",
  },
};

function PaletteBody({ onDone }: { onDone: () => void }) {
  const { jobs } = useClients();
  const navigate = useNavigate();
  const { session } = useSession();
  const isAdmin = hasScope(session?.scopes ?? [], Scope.ADMIN);
  const shownPages = isAdmin ? [...pages, ...adminPages] : pages;
  const [input, setInput] = useState("");
  const q = useQuery("palette-jobs", () =>
    listAllJobs((pageToken) => jobs.listJobs({ pageToken, pageSize: 100 })),
  );

  const go = (to: string) => {
    onDone();
    void navigate(to);
  };
  const runID = input.trim().toLowerCase();
  const isRun = uuidPattern.test(runID);

  return (
    <Box css={listStyle}>
      <Command label="Search jobs, runs and pages" shouldFilter={!isRun}>
        <Command.Input
          autoFocus
          aria-label="Search jobs, runs and pages"
          placeholder="Search jobs, runs and pages"
          value={input}
          onValueChange={setInput}
          style={{
            width: "100%",
            padding: "8px",
            background: "transparent",
            outline: "none",
          }}
        />
        <Command.List>
          {isRun && (
            <Command.Group heading="Runs">
              <Command.Item
                value={`run ${runID}`}
                onSelect={() => go(`/runs/${runID}`)}
              >
                Open run {runID.slice(0, 8)}
              </Command.Item>
            </Command.Group>
          )}
          {!isRun && (
            <>
              <Command.Empty>
                <Text p="2" color="fg.muted">
                  {q.loading ? "Loading jobs…" : "No match."}
                </Text>
              </Command.Empty>
              <Command.Group heading="Pages">
                {shownPages.map((p) => (
                  <Command.Item
                    key={p.to}
                    value={p.label}
                    onSelect={() => go(p.to)}
                  >
                    {p.label}
                  </Command.Item>
                ))}
              </Command.Group>
              {(q.data?.length ?? 0) > 0 && (
                <Command.Group heading="Jobs">
                  {q.data?.map((j) => (
                    <Command.Item
                      key={j.name}
                      value={j.name}
                      onSelect={() => go(`/jobs/${encodeURIComponent(j.name)}`)}
                    >
                      {j.name}
                    </Command.Item>
                  ))}
                </Command.Group>
              )}
            </>
          )}
        </Command.List>
        {q.error && (
          <Box role="alert" p="2" color="fg.error">
            {q.error}
          </Box>
        )}
      </Command>
    </Box>
  );
}
