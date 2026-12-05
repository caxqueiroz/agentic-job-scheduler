import { Badge, Button, Field, Flex, HStack, Input, NativeSelect, Stack, Text } from "@chakra-ui/react";
import { useState, type FormEvent } from "react";
import { LuRefreshCw } from "react-icons/lu";

import { errorMessage } from "../../api";
import { NamespaceRole, SubjectKind, type AccessGrant } from "../../gen/ajs/v1/access_pb";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { ConfirmDialog } from "../../ui/ConfirmDialog";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { Panel } from "../../ui/Panel";
import { Section } from "../../ui/Section";

const roleNames: Record<NamespaceRole, string> = {
  [NamespaceRole.UNSPECIFIED]: "unknown",
  [NamespaceRole.VIEWER]: "viewer",
  [NamespaceRole.RUNNER]: "runner",
  [NamespaceRole.APPROVER]: "approver",
  [NamespaceRole.ADMIN]: "admin",
};

const assignableRoles: { value: NamespaceRole; label: string }[] = [
  { value: NamespaceRole.VIEWER, label: "Viewer" },
  { value: NamespaceRole.RUNNER, label: "Runner" },
  { value: NamespaceRole.APPROVER, label: "Approver" },
  { value: NamespaceRole.ADMIN, label: "Admin" },
];

function columns(onRevoke: (g: AccessGrant) => void): DataColumn<AccessGrant>[] {
  return [
    {
      id: "subject",
      header: "Subject",
      cell: ({ row: { original: g } }) => (
        <HStack gap="2">
          <Badge variant="subtle">{g.subjectKind === SubjectKind.GROUP ? "group" : "user"}</Badge>
          <Stack gap="0">
            <Text as="span" fontWeight="medium">
              {g.displayName || g.subjectId}
            </Text>
            {g.email && (
              <Text as="span" fontSize="xs" color="fg.muted">
                {g.email}
              </Text>
            )}
          </Stack>
          {g.disabled && (
            <Badge variant="subtle" colorPalette="red">
              Disabled
            </Badge>
          )}
        </HStack>
      ),
    },
    {
      id: "role",
      header: "Role",
      cell: ({ row: { original: g } }) => (
        <Badge variant="outline">{roleNames[g.role] ?? "unknown"}</Badge>
      ),
    },
    {
      id: "actions",
      header: "",
      cell: ({ row: { original: g } }) => (
        <Button size="xs" variant="outline" onClick={() => onRevoke(g)}>
          Revoke
        </Button>
      ),
    },
  ];
}

// AccessTab is /admin/access: OpenFGA role grants for the active namespace.
export function AccessTab() {
  const clients = useClients();
  const [subjectKind, setSubjectKind] = useState<SubjectKind>(SubjectKind.USER);
  const [subjectId, setSubjectId] = useState("");
  const [role, setRole] = useState<NamespaceRole>(NamespaceRole.VIEWER);
  const [grantBusy, setGrantBusy] = useState(false);
  const [grantErr, setGrantErr] = useState<string | null>(null);
  const [revoking, setRevoking] = useState<AccessGrant | null>(null);

  const access = useQuery("admin:access", () => clients.access.listNamespaceAccess({}));
  const users = useQuery("admin:known-users", () => clients.access.listKnownUsers({ limit: 100 }));

  const reloadAll = () => {
    access.reload();
    users.reload();
  };

  const handleGrant = async (e: FormEvent) => {
    e.preventDefault();
    const id = subjectId.trim();
    if (!id) return;
    setGrantBusy(true);
    setGrantErr(null);
    try {
      await clients.access.grantNamespaceRole({
        subjectKind,
        subjectId: id,
        role,
      });
      setSubjectId("");
      reloadAll();
    } catch (err) {
      setGrantErr(errorMessage(err));
    } finally {
      setGrantBusy(false);
    }
  };

  const knownUsers = users.data?.users ?? [];

  return (
    <Stack gap="6">
      <Section title="Grant role">
        <Stack as="form" gap="3" onSubmit={(e: FormEvent) => void handleGrant(e)}>
          <Flex gap="3" wrap="wrap" align="flex-end">
            <Field.Root w="auto">
              <Field.Label>Kind</Field.Label>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  aria-label="Subject kind"
                  value={String(subjectKind)}
                  onChange={(e) => {
                    setSubjectKind(Number(e.target.value) as SubjectKind);
                    setSubjectId("");
                  }}
                >
                  <option value={String(SubjectKind.USER)}>User</option>
                  <option value={String(SubjectKind.GROUP)}>Group</option>
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Field.Root>

            {subjectKind === SubjectKind.USER && knownUsers.length > 0 ? (
              <Field.Root flex="1" minW="60">
                <Field.Label>User</Field.Label>
                <NativeSelect.Root size="sm">
                  <NativeSelect.Field
                    aria-label="User"
                    value={subjectId}
                    onChange={(e) => setSubjectId(e.target.value)}
                  >
                    <option value="">Select a signed-in user…</option>
                    {knownUsers.map((u) => (
                      <option key={u.id} value={u.id}>
                        {u.displayName} ({u.email})
                      </option>
                    ))}
                  </NativeSelect.Field>
                  <NativeSelect.Indicator />
                </NativeSelect.Root>
              </Field.Root>
            ) : (
              <Field.Root flex="1" minW="60">
                <Field.Label>{subjectKind === SubjectKind.GROUP ? "Group slug" : "User UUID"}</Field.Label>
                <Input
                  size="sm"
                  value={subjectId}
                  onChange={(e) => setSubjectId(e.target.value)}
                  placeholder={subjectKind === SubjectKind.GROUP ? "ops" : "00000000-0000-0000-0000-000000000000"}
                />
              </Field.Root>
            )}

            <Field.Root w="auto">
              <Field.Label>Role</Field.Label>
              <NativeSelect.Root size="sm">
                <NativeSelect.Field
                  aria-label="Role"
                  value={String(role)}
                  onChange={(e) => setRole(Number(e.target.value) as NamespaceRole)}
                >
                  {assignableRoles.map((r) => (
                    <option key={r.value} value={String(r.value)}>
                      {r.label}
                    </option>
                  ))}
                </NativeSelect.Field>
                <NativeSelect.Indicator />
              </NativeSelect.Root>
            </Field.Root>

            <Button type="submit" size="sm" disabled={grantBusy || subjectId.trim() === ""}>
              Grant role
            </Button>
          </Flex>
          {grantErr && (
            <Text role="alert" color="fg.error" fontSize="sm">
              {grantErr}
            </Text>
          )}
        </Stack>
      </Section>

      <Panel
        title="OpenFGA grants"
        q={access}
        actions={
          <Button size="xs" variant="ghost" onClick={reloadAll}>
            <LuRefreshCw /> Refresh
          </Button>
        }
      >
        {(data) => (
          <DataTable
            caption="OpenFGA namespace grants"
            data={data.grants}
            columns={columns(setRevoking)}
            empty="No OpenFGA grants in this namespace."
            getRowId={(g) => `${g.subjectKind}:${g.subjectId}:${g.role}`}
          />
        )}
      </Panel>

      <ConfirmDialog
        open={revoking !== null}
        onClose={() => setRevoking(null)}
        title="Revoke role"
        confirmLabel="Revoke"
        body={
          <Text fontSize="sm">
            Revoke <strong>{revoking ? roleNames[revoking.role] : ""}</strong> from{" "}
            <strong>{revoking?.displayName || revoking?.subjectId}</strong>? This takes effect immediately in OpenFGA.
          </Text>
        }
        onConfirm={async () => {
          if (!revoking) return;
          await clients.access.revokeNamespaceRole({
            subjectKind: revoking.subjectKind,
            subjectId: revoking.subjectId,
            role: revoking.role,
          });
          setRevoking(null);
          reloadAll();
        }}
      />
    </Stack>
  );
}
