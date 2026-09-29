import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { AlertTriangle, RefreshCw } from "lucide-react";
import { Component, type ErrorInfo, type ReactNode } from "react";

import { useI18n } from "../i18n";

type FailureKind = "release" | "application";

interface State {
  failure: FailureKind | null;
}

interface VitePreloadErrorEvent extends Event {
  payload?: unknown;
}

// ApplicationErrorBoundary owns failures that make the current React tree
// unusable. Route-level request errors remain inside their normal panels.
export class ApplicationErrorBoundary extends Component<{ children: ReactNode }, State> {
  state: State = { failure: null };

  static getDerivedStateFromError(error: unknown): State {
    return { failure: isChunkLoadError(error) ? "release" : "application" };
  }

  componentDidMount() {
    window.addEventListener("vite:preloadError", this.handlePreloadError);
  }

  componentWillUnmount() {
    window.removeEventListener("vite:preloadError", this.handlePreloadError);
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error("React application failed", error, info.componentStack);
  }

  private handlePreloadError = (event: Event) => {
    const preloadError = event as VitePreloadErrorEvent;
    preloadError.preventDefault();
    this.setState({ failure: isChunkLoadError(preloadError.payload) ? "release" : "application" });
  };

  render() {
    if (this.state.failure) return <ApplicationFailure kind={this.state.failure} />;
    return this.props.children;
  }
}

function ApplicationFailure({ kind }: { kind: FailureKind }) {
  const { t } = useI18n();
  const releaseChanged = kind === "release";
  return (
    <main className="grid min-h-dvh place-items-center bg-background p-4">
      <Alert className="w-full max-w-xl" role="alert" status={releaseChanged ? "warning" : "danger"}>
        <Alert.Indicator><AlertTriangle aria-hidden="true" className="size-5" /></Alert.Indicator>
        <Alert.Content>
          <Alert.Title>{t(releaseChanged ? "版本已更新" : "页面加载失败")}</Alert.Title>
        </Alert.Content>
        <Button size="sm" variant={releaseChanged ? "secondary" : "danger-soft"} onPress={() => window.location.reload()}>
          <RefreshCw aria-hidden="true" className="size-4" />{t("重新加载")}
        </Button>
      </Alert>
    </main>
  );
}

function isChunkLoadError(error: unknown) {
  const value = error instanceof Error ? `${error.name}: ${error.message}` : String(error ?? "");
  return /ChunkLoadError|dynamically imported module|module script|Importing a module script failed/i.test(value);
}
