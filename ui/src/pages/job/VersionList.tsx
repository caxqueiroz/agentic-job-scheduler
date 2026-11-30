import { Button, List, Text } from "@chakra-ui/react";
import { useCallback, useEffect, useState } from "react";

import { errorMessage } from "../../api";
import { formatTime } from "../../format";
import type { JobVersion } from "../../gen/ajs/v1/job_pb";
import { linkStyle } from "../../theme";
import { ErrorState, Loading } from "../../ui/States";
import { useClients } from "../../useSession";

const versionPageSize = 50;

type VersionPages = { versions: JobVersion[]; next: string; loading: boolean; error: string | null };

// VersionList shows a job's versions, newest first, a page at a time.
export function VersionList({
  name,
  selected,
  onSelect,
}: {
  name: string;
  selected: number | undefined;
  onSelect: (version: number) => void;
}) {
  const { jobs } = useClients();
  const [state, setState] = useState<VersionPages>({ versions: [], next: "", loading: true, error: null });

  const load = useCallback(
    async (pageToken: string) => {
      setState((s) => ({ ...s, loading: true, error: null }));
      try {
        const res = await jobs.listJobVersions({ jobName: name, pageSize: versionPageSize, pageToken });
        setState((s) => ({
          versions: pageToken ? [...s.versions, ...res.versions] : res.versions,
          next: res.nextPageToken,
          loading: false,
          error: null,
        }));
      } catch (err) {
        setState((s) => ({ ...s, loading: false, error: errorMessage(err) }));
      }
    },
    [jobs, name],
  );
  useEffect(() => {
    void load("");
  }, [load]);

  return (
    <>
      {state.error && <ErrorState message={state.error} />}
      <List.Root listStyle="none" gap="1">
        {state.versions.map((ver) => (
          <List.Item key={ver.version}>
            <Button
              type="button"
              variant="plain"
              size="sm"
              px="0"
              // The selected version is the current one, in bold body text;
              // the others look like links.
              css={ver.version === selected ? { color: "fg", fontWeight: "bold" } : { ...linkStyle, fontWeight: "normal" }}
              aria-current={ver.version === selected ? "true" : undefined}
              onClick={() => onSelect(ver.version)}
            >
              v{ver.version}
            </Button>{" "}
            <Text as="span" color="fg.muted">
              {formatTime(ver.createdAt)}
            </Text>
          </List.Item>
        ))}
      </List.Root>
      {state.loading && <Loading />}
      {state.next && !state.loading && (
        <Button size="sm" variant="outline" mt="2" onClick={() => void load(state.next)}>
          Older versions
        </Button>
      )}
    </>
  );
}
