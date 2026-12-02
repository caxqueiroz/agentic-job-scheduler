import { Button, Dialog, Portal, Text } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";

import { errorMessage } from "../api";

type Props = {
  open: boolean;
  title: string;
  body: ReactNode;
  confirmLabel: string;
  // The action. A rejection shows its message and keeps the dialog open.
  onConfirm: () => Promise<void>;
  onClose: () => void;
};

// ConfirmDialog asks before a revoke, delete or remove. It closes once
// onConfirm resolves; while it runs, the buttons are disabled and the dialog
// cannot be dismissed.
export function ConfirmDialog({ open, title, body, confirmLabel, onConfirm, onClose }: Props) {
  const [busy, setBusy] = useState(false);
  return (
    <Dialog.Root
      lazyMount
      unmountOnExit
      open={open}
      onOpenChange={(e) => {
        if (!e.open && !busy) onClose();
      }}
      closeOnEscape={!busy}
      closeOnInteractOutside={!busy}
      placement="center"
    >
      <Portal>
        <Dialog.Backdrop />
        <Dialog.Positioner>
          <Dialog.Content maxW="md">
            <ConfirmBody title={title} body={body} confirmLabel={confirmLabel} onConfirm={onConfirm} onClose={onClose} busy={busy} setBusy={setBusy} />
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

// ConfirmBody holds the error, so it is gone when the dialog reopens.
function ConfirmBody({
  title,
  body,
  confirmLabel,
  onConfirm,
  onClose,
  busy,
  setBusy,
}: Omit<Props, "open"> & { busy: boolean; setBusy: (busy: boolean) => void }) {
  const [error, setError] = useState<string | null>(null);
  const confirm = async () => {
    setError(null);
    setBusy(true);
    try {
      await onConfirm();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
      return;
    }
    setBusy(false);
    onClose();
  };
  return (
    <>
      <Dialog.Header>
        <Dialog.Title>{title}</Dialog.Title>
      </Dialog.Header>
      <Dialog.Body>
        <Text as="div">{body}</Text>
        {error && (
          <Text role="alert" color="fg.error" fontSize="sm" mt="3" overflowWrap="anywhere">
            {error}
          </Text>
        )}
      </Dialog.Body>
      <Dialog.Footer>
        <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
          Cancel
        </Button>
        <Button type="button" colorPalette="red" onClick={() => void confirm()} disabled={busy} loading={busy} loadingText={confirmLabel}>
          {confirmLabel}
        </Button>
      </Dialog.Footer>
    </>
  );
}
