import { Box, Button, Flex, Text } from "@chakra-ui/react";
import { useState } from "react";
import { LuTriangleAlert } from "react-icons/lu";

// SecretBox shows a new secret (a token or a webhook secret) the one time
// the API returns it, with a Copy button. The caller keeps the secret only in
// its dialog's state, so it is gone when the dialog closes; it is never put in
// the URL, storage, the query cache or the console.
export function SecretBox({ label, secret }: { label: string; secret: string }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    navigator.clipboard?.writeText(secret).then(
      () => setCopied(true),
      () => setCopied(false),
    );
  };
  return (
    <Box role="group" aria-label={label} borderWidth="1px" borderColor="border.warning" bg="bg.warning" rounded="md" p="3">
      <Flex align="center" gap="2">
        <Text
          as="code"
          flex="1"
          minW="0"
          fontFamily="mono"
          fontSize="sm"
          overflowWrap="anywhere"
          bg="bg.panel"
          borderWidth="1px"
          rounded="sm"
          px="2"
          py="1"
        >
          {secret}
        </Text>
        <Button size="xs" variant="outline" onClick={copy}>
          {copied ? "Copied" : "Copy"}
        </Button>
      </Flex>
      <Flex align="center" gap="1.5" mt="2" fontSize="sm">
        <Box as="span" color="fg.warning" display="inline-flex">
          <LuTriangleAlert aria-hidden />
        </Box>
        <Text>Copy this now. You won't see it again.</Text>
      </Flex>
    </Box>
  );
}
