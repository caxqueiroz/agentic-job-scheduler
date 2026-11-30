import type { JsonValue } from "@bufbuild/protobuf";
import { Code, Text } from "@chakra-ui/react";

import { redact } from "../redact";

// JsonView shows a JSON value with secret-looking keys redacted.
export function JsonView({ value }: { value: JsonValue | undefined }) {
  if (value === undefined) {
    return <Text as="span" color="fg.muted">none</Text>;
  }
  return (
    <Code as="pre" display="block" p="3" overflow="auto" maxH="20rem" whiteSpace="pre">
      {JSON.stringify(redact(value), null, 2)}
    </Code>
  );
}
