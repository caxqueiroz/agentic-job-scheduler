import { Alert, Button } from "@chakra-ui/react";
import { Component, type ReactNode } from "react";

import { ChunkLoadError } from "../chunkReload";

type Props = {
  // The current route: a new one clears the error, so the menu still works.
  resetKey: string;
  reload?: () => void;
  children: ReactNode;
};

type State = { error: unknown; key: string };

// PageBoundary keeps a page that fails (most often its chunk not loading
// after an update) from blanking the whole app.
export class PageBoundary extends Component<Props, State> {
  state: State = { error: null, key: this.props.resetKey };

  static getDerivedStateFromError(error: unknown): Partial<State> {
    return { error: error ?? new Error("unknown error") };
  }

  static getDerivedStateFromProps(props: Props, state: State): Partial<State> | null {
    return props.resetKey === state.key ? null : { error: null, key: props.resetKey };
  }

  render() {
    if (this.state.error === null) {
      return this.props.children;
    }
    // A lazy page that failed stays failed until the app loads again.
    const reload = this.props.reload ?? (() => window.location.reload());
    const message =
      this.state.error instanceof ChunkLoadError
        ? "This page could not be loaded. The app was probably updated."
        : "This page hit an error.";
    return (
      <Alert.Root status="error" role="alert" my="3">
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Description>{message}</Alert.Description>
        </Alert.Content>
        <Button size="sm" variant="outline" onClick={reload}>
          Reload
        </Button>
      </Alert.Root>
    );
  }
}
