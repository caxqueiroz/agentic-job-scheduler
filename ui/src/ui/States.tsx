import { Alert, Button, Text } from "@chakra-ui/react";
import type { ReactNode } from "react";

export function Loading() {
  return (
    <Text color="fg.muted" role="status">
      Loading…
    </Text>
  );
}

export function ErrorState({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <Alert.Root status="error" role="alert" my="3">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Description>{message}</Alert.Description>
      </Alert.Content>
      {onRetry && (
        <Button size="sm" variant="outline" onClick={onRetry}>
          Retry
        </Button>
      )}
    </Alert.Root>
  );
}

export function EmptyState({ children }: { children: ReactNode }) {
  return (
    <Text color="fg.muted" my="3">
      {children}
    </Text>
  );
}
