// The card's side of the MCP Apps protocol
// (https://modelcontextprotocol.io/extensions/apps): JSON-RPC over postMessage
// with the chat that renders it. Message names and shapes follow
// @modelcontextprotocol/ext-apps (spec.types.ts, protocol 2026-01-26).

const PROTOCOL_VERSION = "2026-01-26";

export type HostContext = {
  theme?: "light" | "dark";
  styles?: {
    variables?: Record<string, string | undefined>;
    css?: { fonts?: string };
  };
  [key: string]: unknown;
};

export type HostCapabilities = {
  openLinks?: object;
  serverTools?: object;
  updateModelContext?: object;
  [key: string]: unknown;
};

export type CallToolResult = {
  content?: Array<{ type: string; text?: string }>;
  structuredContent?: unknown;
  isError?: boolean;
  _meta?: Record<string, unknown>;
};

type Message = {
  jsonrpc: "2.0";
  id?: number | string;
  method?: string;
  params?: any;
  result?: any;
  error?: { code: number; message: string };
};

export class Host {
  capabilities: HostCapabilities = {};

  onToolInput?: (args: Record<string, unknown>) => void;
  onToolResult?: (result: CallToolResult) => void;
  onToolCancelled?: (reason?: string) => void;
  onHostContextChanged?: (ctx: HostContext) => void;
  /** Called before the host removes the card; the host waits for it. */
  onTeardown?: () => Promise<void>;

  private nextId = 1;
  private pending = new Map<number | string, { resolve: (r: any) => void; reject: (e: Error) => void }>();

  constructor() {
    window.addEventListener("message", this.receive);
  }

  /** Does the handshake and returns the host's context (theme, styles, ...). */
  async connect(): Promise<HostContext> {
    const result = await this.request("ui/initialize", {
      appInfo: { name: "split", version: "2.0.0" },
      appCapabilities: {},
      protocolVersion: PROTOCOL_VERSION,
    });
    this.capabilities = result?.hostCapabilities ?? {};
    this.notify("ui/notifications/initialized", {});
    return result?.hostContext ?? {};
  }

  /**
   * Calls one of the server's tools through the host. Gives up after
   * timeoutMs, since a host may never answer (the call may still have run).
   */
  async callTool(name: string, args: Record<string, unknown>, timeoutMs = 15000): Promise<CallToolResult> {
    const result: CallToolResult = await this.request("tools/call", { name, arguments: args }, timeoutMs);
    if (result.isError) {
      throw new Error(textOf(result) || `${name} failed`);
    }
    return result;
  }

  /** Tells the model, from its next turn on, what changed in the card. */
  updateModelContext(text: string): Promise<unknown> {
    return this.request("ui/update-model-context", { content: [{ type: "text", text }] });
  }

  async openLink(url: string): Promise<void> {
    try {
      const result = await this.request("ui/open-link", { url });
      if (!result?.isError) return;
    } catch {
      // Fall through to opening it ourselves.
    }
    window.open(url, "_blank", "noopener");
  }

  sizeChanged(height: number) {
    this.notify("ui/notifications/size-changed", { height });
  }

  private send(message: Omit<Message, "jsonrpc">) {
    window.parent.postMessage({ jsonrpc: "2.0", ...message }, "*");
  }

  private request(method: string, params: unknown, timeoutMs?: number): Promise<any> {
    const id = this.nextId++;
    this.send({ id, method, params });
    return new Promise((resolve, reject) => {
      if (timeoutMs === undefined) {
        this.pending.set(id, { resolve, reject });
        return;
      }
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error("the chat didn't answer in time"));
      }, timeoutMs);
      const done = () => clearTimeout(timer);
      this.pending.set(id, {
        resolve: (r) => (done(), resolve(r)),
        reject: (e) => (done(), reject(e)),
      });
    });
  }

  private notify(method: string, params: unknown) {
    this.send({ method, params });
  }

  private receive = (event: MessageEvent) => {
    if (event.source !== window.parent) return;
    const msg = event.data as Message;
    if (!msg || msg.jsonrpc !== "2.0") return;

    if (msg.method === undefined) {
      // A response to one of our requests.
      const p = msg.id !== undefined ? this.pending.get(msg.id) : undefined;
      if (!p) return;
      this.pending.delete(msg.id!);
      if (msg.error) p.reject(new Error(msg.error.message));
      else p.resolve(msg.result);
      return;
    }

    if (msg.id !== undefined) {
      // A request from the host.
      if (msg.method === "ui/resource-teardown") {
        // Give unsaved changes a moment to save, but don't hold the host up:
        // it may not answer tool calls while it tears the card down.
        const id = msg.id;
        const timeout = new Promise((resolve) => setTimeout(resolve, 1500));
        Promise.race([Promise.resolve(this.onTeardown?.()).catch(() => {}), timeout]).then(() =>
          this.send({ id, result: {} }),
        );
      } else if (msg.method === "ping") {
        this.send({ id: msg.id, result: {} });
      } else {
        this.send({ id: msg.id, error: { code: -32601, message: `Method not found: ${msg.method}` } });
      }
      return;
    }

    const params = msg.params ?? {};
    switch (msg.method) {
      case "ui/notifications/tool-input":
        this.onToolInput?.(params.arguments ?? {});
        break;
      case "ui/notifications/tool-result":
        this.onToolResult?.(params);
        break;
      case "ui/notifications/tool-cancelled":
        this.onToolCancelled?.(params.reason);
        break;
      case "ui/notifications/host-context-changed":
        this.onHostContextChanged?.(params);
        break;
    }
  };
}

export function textOf(result: CallToolResult): string {
  return (result.content ?? [])
    .filter((c) => c.type === "text" && c.text)
    .map((c) => c.text)
    .join("\n");
}

/** Applies the host's theme, CSS variables and fonts to the page. */
export function applyHostContext(ctx: HostContext) {
  const root = document.documentElement;
  if (ctx.theme === "light" || ctx.theme === "dark") {
    root.dataset.theme = ctx.theme;
    root.style.colorScheme = ctx.theme;
  }
  for (const [name, value] of Object.entries(ctx.styles?.variables ?? {})) {
    if (name.startsWith("--") && typeof value === "string") root.style.setProperty(name, value);
  }
  const fonts = ctx.styles?.css?.fonts;
  if (fonts && !document.getElementById("host-fonts")) {
    const style = document.createElement("style");
    style.id = "host-fonts";
    style.textContent = fonts;
    document.head.appendChild(style);
  }
}
