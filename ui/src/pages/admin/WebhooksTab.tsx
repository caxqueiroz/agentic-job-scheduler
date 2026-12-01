import { Button, Code, Flex, HStack } from "@chakra-ui/react";
import { useState } from "react";
import { LuPlus, LuTrash2 } from "react-icons/lu";

import type { Webhook } from "../../gen/ajs/v1/webhook_pb";
import { AppLink } from "../../ui/AppLink";
import { ConfirmDialog } from "../../ui/ConfirmDialog";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { Panel } from "../../ui/Panel";
import { When } from "../../ui/When";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { NewWebhookDialog } from "./NewWebhookDialog";

function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    navigator.clipboard?.writeText(text).then(
      () => setCopied(true),
      () => setCopied(false),
    );
  };
  return (
    <Button size="xs" variant="outline" aria-label={`Copy ${text}`} onClick={copy}>
      {copied ? "Copied" : "Copy"}
    </Button>
  );
}

const kindOf = (w: Webhook) => (w.eventName ? `Event: ${w.eventName}` : "Runs");

// WebhooksTab is the Webhooks tab of the Admin page: every job's webhooks,
// with New webhook and Delete. AdminPage renders it only for an admin token.
export function WebhooksTab() {
  const { webhooks } = useClients();
  const q = useQuery("admin-webhooks", () => webhooks.listWebhooks({ jobName: "" }));
  const [creating, setCreating] = useState(false);
  // The webhook the confirm dialog is about, kept whole so a reload of the
  // table cannot change which one is deleted.
  const [deleting, setDeleting] = useState<Webhook | null>(null);

  const columns: DataColumn<Webhook>[] = [
    {
      id: "job",
      header: "Job",
      cell: ({ row: { original: w } }) => <AppLink to={`/jobs/${encodeURIComponent(w.jobName)}/events`}>{w.jobName}</AppLink>,
    },
    { id: "kind", header: "Kind", cell: ({ row }) => kindOf(row.original) },
    {
      id: "path",
      header: "Path",
      cell: ({ row: { original: w } }) => (
        <HStack gap="2">
          <Code>{w.path}</Code>
          <CopyButton text={w.path} />
        </HStack>
      ),
    },
    { id: "created", header: "Created", cell: ({ row }) => <When at={row.original.createdAt} /> },
    { id: "lastUsed", header: "Last used", cell: ({ row }) => <When at={row.original.lastUsedAt} /> },
    {
      id: "actions",
      header: "",
      cell: ({ row: { original: w } }) => (
        <Button size="xs" variant="outline" colorPalette="red" aria-label={`Delete ${kindOf(w)} webhook of ${w.jobName}`} onClick={() => setDeleting(w)}>
          <LuTrash2 aria-hidden /> Delete
        </Button>
      ),
    },
  ];

  return (
    <>
      <Flex justify="flex-end" mb="3">
        <Button size="sm" colorPalette="blue" onClick={() => setCreating(true)}>
          <LuPlus aria-hidden /> New webhook
        </Button>
      </Flex>
      <Panel title="Webhooks" q={q}>
        {(data) => (
          <DataTable columns={columns} data={data.webhooks} caption="Webhooks" empty="No webhooks yet." getRowId={(w) => w.id} />
        )}
      </Panel>
      <NewWebhookDialog open={creating} onClose={() => setCreating(false)} existing={q.data?.webhooks ?? []} onCreated={q.reload} />
      <ConfirmDialog
        open={deleting !== null}
        title="Delete webhook"
        body={
          deleting && (
            <>
              Delete the {deleting.eventName ? `webhook for event ${deleting.eventName}` : "run webhook"} of {deleting.jobName}? Senders using its
              secret will stop working.
            </>
          )
        }
        confirmLabel="Delete webhook"
        onConfirm={async () => {
          if (!deleting) return;
          if (deleting.eventName) {
            await webhooks.deleteEventWebhook({ jobName: deleting.jobName, eventName: deleting.eventName });
          } else {
            await webhooks.deleteWebhook({ jobName: deleting.jobName });
          }
          q.reload();
        }}
        onClose={() => setDeleting(null)}
      />
    </>
  );
}
