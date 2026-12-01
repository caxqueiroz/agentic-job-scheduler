import { Badge, Button, Checkbox, Flex, HStack, Text } from "@chakra-ui/react";
import { useEffect, useMemo, useState } from "react";
import { LuPlus, LuRefreshCw } from "react-icons/lu";

import { errorMessage } from "../../api";
import { none } from "../../format";
import type { Token } from "../../gen/ajs/v1/token_pb";
import { useQuery } from "../../useQuery";
import { useClients, useSession } from "../../useSession";
import { ConfirmDialog } from "../../ui/ConfirmDialog";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { Panel } from "../../ui/Panel";
import { ErrorState } from "../../ui/States";
import { When } from "../../ui/When";
import { NewTokenDialog } from "./NewTokenDialog";
import { scopeLabel } from "./scopes";

const pageSize = 100;

function columns(
  currentId: string,
  revoke: (t: Token) => void,
): DataColumn<Token>[] {
  return [
    {
      id: "name",
      header: "Name",
      cell: ({ row: { original: t } }) => (
        <HStack gap="2">
          <Text as="span">{t.name}</Text>
          {t.id === currentId && !t.revokedAt && (
            <Badge variant="subtle" colorPalette="blue">
              This token
            </Badge>
          )}
        </HStack>
      ),
    },
    {
      id: "status",
      header: "Status",
      cell: ({ row: { original: t } }) =>
        t.revokedAt ? (
          <Badge variant="subtle" colorPalette="gray">
            Revoked
          </Badge>
        ) : (
          <Badge variant="subtle" colorPalette="green">
            Active
          </Badge>
        ),
    },
    {
      id: "scopes",
      header: "Scopes",
      cell: ({ row: { original: t } }) => (
        <HStack gap="1" wrap="wrap">
          {t.scopes.map((s) => (
            <Badge key={s} variant="outline">
              {scopeLabel(s)}
            </Badge>
          ))}
        </HStack>
      ),
    },
    {
      id: "created",
      header: "Created",
      cell: ({ row }) => <When at={row.original.createdAt} />,
    },
    {
      id: "lastUsed",
      header: "Last used",
      cell: ({ row: { original: t } }) =>
        t.lastUsedAt ? <When at={t.lastUsedAt} /> : none,
    },
    {
      id: "actions",
      header: "",
      cell: ({ row: { original: t } }) =>
        t.revokedAt ? null : (
          <Button
            size="xs"
            variant="outline"
            colorPalette="red"
            aria-label={`Revoke ${t.name}`}
            onClick={() => revoke(t)}
          >
            Revoke
          </Button>
        ),
    },
  ];
}

// TokensTab lists the namespace's API tokens, creates new ones and revokes
// them. AdminPage renders it only for an admin token.
export function TokensTab() {
  const { tokens } = useClients();
  const { session, signOut } = useSession();
  const first = useQuery("admin-tokens", () => tokens.listTokens({ pageSize }));
  const [showRevoked, setShowRevoked] = useState(false);
  const [creating, setCreating] = useState(false);
  // The token the confirm names. It is the Token itself, never a row index, so
  // a reload while the dialog is open cannot change what is revoked.
  const [revoking, setRevoking] = useState<Token | null>(null);

  // Pages after the first, fetched by Load more; dropped whenever the first
  // page is reloaded.
  const [more, setMore] = useState<{ items: Token[]; token: string | null }>({
    items: [],
    token: null,
  });
  const [moreError, setMoreError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    setMore({ items: [], token: null });
    setMoreError(null);
  }, [first.data]);

  const next = more.token ?? first.data?.nextPageToken ?? "";
  const loadMore = async () => {
    setBusy(true);
    setMoreError(null);
    try {
      const res = await tokens.listTokens({ pageSize, pageToken: next });
      setMore((m) => ({
        items: [...m.items, ...res.tokens],
        token: res.nextPageToken,
      }));
    } catch (err) {
      setMoreError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const all = useMemo(
    () => [...(first.data?.tokens ?? []), ...more.items],
    [first.data, more.items],
  );
  const rows = useMemo(
    () => (showRevoked ? all : all.filter((t) => !t.revokedAt)),
    [all, showRevoked],
  );
  const cols = useMemo(
    () => columns(session?.tokenId ?? "", setRevoking),
    [session?.tokenId],
  );

  const isCurrent = revoking !== null && revoking.id === session?.tokenId;

  return (
    <>
      <Panel title="Tokens" q={first}>
        {() => (
          <>
            <Flex
              justify="space-between"
              align="center"
              mb="3"
              gap="3"
              wrap="wrap"
            >
              <Checkbox.Root
                size="sm"
                checked={showRevoked}
                onCheckedChange={(e) => setShowRevoked(e.checked === true)}
              >
                <Checkbox.HiddenInput />
                <Checkbox.Control />
                <Checkbox.Label>Show revoked</Checkbox.Label>
              </Checkbox.Root>
              <HStack gap="2">
                <Button size="sm" variant="outline" onClick={first.reload}>
                  <LuRefreshCw aria-hidden /> Refresh
                </Button>
                <Button
                  size="sm"
                  colorPalette="blue"
                  onClick={() => setCreating(true)}
                >
                  <LuPlus aria-hidden /> New token
                </Button>
              </HStack>
            </Flex>
            <DataTable
              columns={cols}
              data={rows}
              caption="Tokens"
              empty="No tokens."
              getRowId={(t) => t.id}
            />
            {moreError && (
              <ErrorState message={moreError} onRetry={() => void loadMore()} />
            )}
            {next && (
              <Button
                mt="3"
                variant="outline"
                loading={busy}
                onClick={() => void loadMore()}
              >
                Load more
              </Button>
            )}
          </>
        )}
      </Panel>
      <NewTokenDialog
        open={creating}
        onClose={() => setCreating(false)}
        onCreated={first.reload}
      />
      <ConfirmDialog
        open={revoking !== null}
        title={revoking ? `Revoke token ${revoking.name}?` : "Revoke token?"}
        body={
          revoking && (
            <>
              <Text as="span" display="block">
                Anything that uses the token <b>{revoking.name}</b> stops
                working. This cannot be undone.
              </Text>
              {isCurrent && (
                <Text as="span" display="block" mt="2" fontWeight="medium">
                  You are signed in with this token. Revoking it signs you out.
                </Text>
              )}
            </>
          )
        }
        confirmLabel="Revoke"
        onConfirm={async () => {
          if (!revoking) return;
          await tokens.revokeToken({ id: revoking.id });
          // The session's own token no longer works: sign out now rather
          // than wait for the next call to be refused.
          if (isCurrent) {
            signOut();
            return;
          }
          first.reload();
        }}
        onClose={() => setRevoking(null)}
      />
    </>
  );
}
