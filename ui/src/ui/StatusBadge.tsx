import { Badge, Icon } from "@chakra-ui/react";

import { statusStyle } from "../theme";

type Props = {
  status: string;
  // The "late by …" text of lateText, shown as a second badge.
  late?: string | null;
};

// One is a single badge: the style of status, the text of text (the status
// itself by default).
function One({ status, text }: { status: string; text?: string }) {
  const { palette, icon, label } = statusStyle(status);
  return (
    <Badge
      className="badge"
      variant="outline"
      size="md"
      gap="1"
      color={`status.${palette}.fg`}
      bg={`status.${palette}.bg`}
      borderColor={`status.${palette}.border`}
      borderWidth="1px"
    >
      <Icon as={icon} aria-hidden="true" boxSize="3.5" />
      {text ?? label}
    </Badge>
  );
}

// StatusBadge shows a status with its icon, so colour is never the only
// signal. late adds the "late by …" badge beside it.
export function StatusBadge({ status, late }: Props) {
  return (
    <>
      <One status={status} />
      {late && (
        <>
          {" "}
          <One status="late" text={late} />
        </>
      )}
    </>
  );
}
