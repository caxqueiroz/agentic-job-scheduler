import { Text } from "@chakra-ui/react";
import { Component, type ReactNode } from "react";

// ChartBoundary keeps a chart chunk that fails to load inside its card.
export class ChartBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    if (this.state.failed) {
      return (
        <Text color="fg.muted" fontSize="13px" role="alert">
          The chart could not be loaded. Reload the page to try again.
        </Text>
      );
    }
    return this.props.children;
  }
}
