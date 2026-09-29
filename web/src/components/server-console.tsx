import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Modal } from "@heroui/react/modal";
import { AlertTriangle, Camera, Terminal } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";

import { apiMessage } from "../api/client";
import { useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { impersonatedUserID } from "../lib/session";
import { Status } from "./ui";

function consoleProtocols() {
  return impersonatedUserID ? ["binary", "virtoka.impersonate-user." + impersonatedUserID] : ["binary"];
}

type ConsoleState = "connecting" | "connected" | "disconnected" | "failed";

type ConsoleSession = {
  url: string;
  password: string;
  expires_at: string;
};

export function ServerConsole({ serverID, serverName, serial = false }: { serverID: string; serverName: string; serial?: boolean }) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [session, setSession] = useState<ConsoleSession | null>(null);

  const handleOpenChange = async (open: boolean) => {
    if (!open) {
      setSession(null);
      return;
    }

    const created = await mutation.run<ConsoleSession>(
      "/api/v1/servers/" + encodeURIComponent(serverID) + (serial ? "/serial-console-tickets" : "/console-tickets"),
      { method: "POST", body: {} },
    );
    if (created) setSession(created);
  };

  return (
    <Modal isOpen={session !== null} onOpenChange={handleOpenChange}>
      <Button isPending={mutation.pending} size="sm" variant="secondary">
        <Terminal className="size-4" />{t(serial ? "串口控制台" : "控制台")}
      </Button>
      {mutation.error ? <span className="text-xs text-danger">{mutation.error}</span> : null}
      <Modal.Backdrop variant="blur">
        {/* noVNC measures the screen during connection, including any entrance scale. */}
        <Modal.Container className="animate-none" placement="center" size="cover" scroll="inside">
          <Modal.Dialog className="flex h-[min(86dvh,860px)] w-full max-w-[1320px] flex-col gap-0 overflow-hidden rounded-lg border border-border bg-background p-0 shadow-xl">
            <Modal.CloseTrigger aria-label={t("关闭控制台")} />
            <Modal.Header className="min-w-0 gap-0 border-b border-border py-3 pr-12 pl-4">
              <Modal.Heading className="truncate text-sm font-semibold">{t(serial ? "串口控制台" : "VNC 控制台")}</Modal.Heading>
              <p className="truncate font-mono text-xs text-muted">{serverName} · {serverID}</p>
            </Modal.Header>
            <Modal.Body className="mx-0 min-h-0 flex-1 overflow-hidden p-0">
              {session ? serial ? <SerialConsole session={session} /> : <VNC serverName={serverName} session={session} /> : null}
            </Modal.Body>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal>
  );
}

function SerialConsole({ session }: { session: ConsoleSession }) {
  const { t } = useI18n();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [state, setState] = useState<ConsoleState>("connecting");

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    let active = true;
    let dispose = () => {};
    void Promise.all([import("@xterm/xterm"), import("@xterm/addon-fit"), import("@xterm/xterm/css/xterm.css")])
      .then(([{ Terminal: Xterm }, { FitAddon }]) => {
        if (!active) return;
        const url = websocketURL(session.url);
        const terminal = new Xterm({ scrollback: 5000, screenReaderMode: true, fontSize: 14 });
        const fit = new FitAddon();
        const observer = new ResizeObserver(() => fit.fit());
        dispose = () => { observer.disconnect(); terminal.dispose(); };
        terminal.loadAddon(fit);
        terminal.open(container);
        observer.observe(container);
        fit.fit();
        const socket = new WebSocket(url, consoleProtocols());
        socket.binaryType = "arraybuffer";
        socket.onopen = () => { setState("connected"); terminal.focus(); };
        socket.onmessage = (event: MessageEvent<ArrayBuffer>) => terminal.write(new Uint8Array(event.data));
        socket.onerror = () => setState("failed");
        socket.onclose = (event) => setState(event.wasClean && event.code === 1000 ? "disconnected" : "failed");
        const encoder = new TextEncoder();
        const input = terminal.onData((value) => {
          if (socket.readyState === WebSocket.OPEN) socket.send(encoder.encode(value));
        });
        dispose = () => {
          socket.onopen = socket.onmessage = socket.onerror = socket.onclose = null;
          socket.close();
          input.dispose();
          observer.disconnect();
          terminal.dispose();
        };
      })
      .catch(() => { dispose(); if (active) setState("failed"); });
    return () => { active = false; dispose(); };
  }, [session.url]);

  return <div className="relative h-full bg-black p-3">
    <div ref={containerRef} className="h-full min-w-0 overflow-hidden" aria-label={t("串口控制台")} />
    {state !== "connected" ? <div className="pointer-events-none absolute bottom-3 right-3"><Status value={state} /></div> : null}
  </div>;
}

function VNC({ session, serverName }: { session: ConsoleSession; serverName: string }) {
  const { t } = useI18n();
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [state, setState] = useState<ConsoleState>("connecting");
  const [message, setMessage] = useState("");
  const url = useMemo(() => websocketURL(session.url), [session.url]);

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    let active = true;
    let disconnect = () => {};
    setState("connecting");
    setMessage("");

    void import("@novnc/novnc")
      .then(({ default: RFB }) => {
        if (!active) return;
        const rfb = new RFB(container, url, { credentials: { password: session.password }, wsProtocols: consoleProtocols() });
        rfb.focusOnClick = true;
        rfb.resizeSession = true;
        rfb.scaleViewport = true;
        rfb.viewOnly = false;
        const connected = () => active && setState("connected");
        const closed = (event: Event) => {
          if (!active) return;
          const clean = Boolean((event as CustomEvent<{ clean?: boolean }>).detail?.clean);
          setState(clean ? "disconnected" : "failed");
          setMessage(clean ? t("控制台连接已关闭") : t("控制台连接失败"));
        };
        const credentials = () => rfb.sendCredentials({ password: session.password });
        rfb.addEventListener("connect", connected);
        rfb.addEventListener("disconnect", closed);
        rfb.addEventListener("credentialsrequired", credentials);
        disconnect = () => {
          rfb.removeEventListener("connect", connected);
          rfb.removeEventListener("disconnect", closed);
          rfb.removeEventListener("credentialsrequired", credentials);
          rfb.disconnect();
        };
      })
      .catch((error: unknown) => {
        if (!active) return;
        setState("failed");
        setMessage(apiMessage(error));
      });

    return () => {
      active = false;
      disconnect();
    };
  }, [session.password, t, url]);

  const downloadScreenshot = () => {
    const canvas = containerRef.current?.querySelector("canvas");
    if (!(canvas instanceof HTMLCanvasElement)) {
      setMessage(t("控制台画面尚未就绪"));
      return;
    }
    canvas.toBlob((blob) => {
      if (!blob) {
        setMessage(t("无法导出控制台截图"));
        return;
      }
      const objectURL = URL.createObjectURL(blob);
      const link = document.createElement("a");
      const safeName = serverName.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "") || "server";
      link.href = objectURL;
      link.download = `${safeName}-${new Date().toISOString().replace(/[:.]/g, "-")}.png`;
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(objectURL), 0);
    }, "image/png");
  };

  return (
    <div className="relative h-full bg-black">
      <div ref={containerRef} className="h-full min-w-0 overflow-hidden [&_canvas]:mx-auto [&_canvas]:block" />
      {state === "connected" ? <Button className="absolute right-3 top-3" size="sm" variant="secondary" onPress={downloadScreenshot}><Camera className="size-4" />{t("下载截图")}</Button> : null}
      {state !== "connected" ? (
        <div className="pointer-events-none absolute inset-x-0 top-4 flex justify-center px-4">
          {state === "failed" ? (
            <Alert className="pointer-events-auto max-w-lg" status="danger">
              <Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator>
              <Alert.Content><Alert.Description>{message}</Alert.Description></Alert.Content>
            </Alert>
          ) : <Status value={state} />}
        </div>
      ) : null}
    </div>
  );
}

function websocketURL(path: string) {
  const url = new URL(path, window.location.href);
  url.protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  return url.toString();
}
