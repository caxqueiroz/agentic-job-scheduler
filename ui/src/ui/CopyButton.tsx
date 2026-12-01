import { Button } from "@chakra-ui/react";
import { useState } from "react";

// CopyButton copies text to the clipboard and says "Copied". Its accessible
// name is "Copy <text>".
export function CopyButton({ text }: { text: string }) {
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
