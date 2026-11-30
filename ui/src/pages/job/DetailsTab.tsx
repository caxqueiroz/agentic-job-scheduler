import { Text } from "@chakra-ui/react";
import type { JsonValue } from "@bufbuild/protobuf";
import { useParams } from "react-router";

import { none } from "../../format";
import { scheduleOf } from "../../spec";
import { JsonView } from "../../ui/JsonView";
import { Facts, Section } from "../../ui/Section";
import { ErrorState, Loading } from "../../ui/States";
import { When } from "../../ui/When";
import { useJobVersion } from "./useJobVersion";

// DetailsTab is the job's spec facts. It and the Code tab are the only places
// that show the cron expression, labelled "Cron".
export function DetailsTab() {
  const name = useParams().name ?? "";
  const { version, spec, error, loading } = useJobVersion(name);
  if (error) return <ErrorState message={error} />;
  if (!version) return loading ? <Loading /> : null;
  const schedule = spec?.schedule;
  const cron = schedule?.cron || (schedule?.businessDay ? (scheduleOf(spec) ?? "") : "");
  return (
    <Section title="Details">
      <Facts
        items={[
          ["Description", spec?.description || none],
          ["Version", String(version.version)],
          ["Code ref", version.codeRef || none],
          [
            "Spec digest",
            <Text key="d" as="span" fontFamily="mono" wordBreak="break-all">
              {version.specDigest}
            </Text>,
          ],
          ["Deployed", <When key="t" at={version.createdAt} />],
          ["Cron", cron ? <Text key="c" as="span" fontFamily="mono">{cron}</Text> : none],
          ["Time zone", schedule?.timezone || none],
          ["Input schema", spec?.inputSchema ? <JsonView key="s" value={spec.inputSchema as JsonValue} /> : none],
        ]}
      />
    </Section>
  );
}
