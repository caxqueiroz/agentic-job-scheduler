import { Box, Button, HStack, Stack, Text } from "@chakra-ui/react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useParams } from "react-router";

import { scheduleOf } from "../../spec";
import { ErrorState, Loading } from "../../ui/States";
import { Facts, Section } from "../../ui/Section";
import { When } from "../../ui/When";
import { formatSpec } from "./diff";
import { useJobVersion } from "./useJobVersion";

// CodeTab shows the formatted spec of the selected version. A spec that does
// not decode into a job spec is still shown, as the text the server stored.
export function CodeTab() {
  const { name = "" } = useParams();
  const { version, spec, loading, error } = useJobVersion(name);
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);

  const text = useMemo(
    () => (version ? formatSpec(JSON.stringify(version.spec ?? {})) : ""),
    [version],
  );
  const lines = useMemo(() => text.split("\n"), [text]);

  if (error) return <ErrorState message={error} />;
  if (!version) return loading ? <Loading /> : null;

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      return;
    }
    setCopied(true);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), 2000);
  };

  return (
    <Stack gap="4">
      <Section title={`Version ${version.version}`}>
        <Facts
          items={[
            ["Code ref", version.codeRef],
            [
              "Spec digest",
              <Text key="d" fontFamily="mono" wordBreak="break-all">
                {version.specDigest}
              </Text>,
            ],
            ["Deployed", <When key="t" at={version.createdAt} />],
            ["Schedule", scheduleOf(spec) ?? "Runs when triggered"],
          ]}
        />
      </Section>
      <Section title="Spec">
        <HStack justify="flex-end" mb="2">
          <Button size="sm" variant="outline" onClick={() => void copy()}>
            {copied ? "Copied" : "Copy"}
          </Button>
        </HStack>
        <Box
          as="pre"
          fontFamily="mono"
          fontSize="sm"
          overflow="auto"
          maxH="70vh"
          borderWidth="1px"
          rounded="md"
          p="2"
          tabIndex={0}
          aria-label="Job spec"
        >
          {lines.map((line, i) => (
            <Box as="div" key={i} display="flex" gap="3">
              <Box
                as="span"
                color="fg.muted"
                minW="4ch"
                textAlign="end"
                userSelect="none"
                aria-hidden="true"
              >
                {i + 1}
              </Box>
              <Box as="span" whiteSpace="pre">
                {line}
              </Box>
            </Box>
          ))}
        </Box>
      </Section>
    </Stack>
  );
}
