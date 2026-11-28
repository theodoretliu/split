import React, { useCallback, useEffect, useRef, useState } from "react";
import QRCode from "react-qr-code";
import { applyHostContext, CallToolResult, Host, textOf } from "./host";

// The split as the MCP tools return it (splitResult in internal/server/mcp.go).
type Item = { name: string; price: number | null; splitters: string[] };
type Split = {
  split_id: string;
  edit_token?: string;
  share_url: string;
  description: string;
  splitters: string[];
  items: Item[];
  total: number | null;
  owes?: { name: string; amount: number }[];
  warnings?: string[];
};

type State =
  | { kind: "loading"; message: string }
  | { kind: "failed"; message: string }
  | { kind: "ready" };

const money = (n: number) => `$${n.toFixed(2)}`;

function splitOf(result: CallToolResult): Split | null {
  const s = result.structuredContent as Split | undefined;
  return s && typeof s.share_url === "string" ? s : null;
}

export function Card({ host }: { host: Host }) {
  const [state, setState] = useState<State>({ kind: "loading", message: "Loading…" });
  // The split as the server last returned it.
  const [split, setSplit] = useState<Split | null>(null);
  // Assignments the user has made that the server hasn't confirmed yet, by item index.
  const [pending, setPending] = useState<Record<number, string[]>>({});
  const [editable, setEditable] = useState(false);
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState("");

  const splitRef = useRef<Split | null>(null);
  const toolArgs = useRef<Record<string, unknown>>({});
  const editToken = useRef("");
  const queue = useRef(new Map<number, string[]>());
  const draining = useRef(false);

  const show = useCallback((s: Split) => {
    splitRef.current = s;
    setSplit(s);
  }, []);

  // Loads the split's current contents: the result this card was made from
  // may be old (the user may have changed the split since, here or in chat).
  // Editing is only allowed once that has worked.
  const refresh = useCallback(async () => {
    const s = splitRef.current;
    if (!s) return;
    try {
      const latest = splitOf(await host.callTool("get_split", { split_id: s.split_id }));
      if (!latest) throw new Error("get_split returned no split");
      show(latest);
      setEditable(true);
    } catch {
      setEditable(false);
      setNotice("Couldn't load the latest version of this split, so it can't be changed here.");
    }
  }, [host, show]);

  const tellModel = useCallback(
    (s: Split) => {
      if (!host.capabilities.updateModelContext) return;
      const items = s.items
        .map((it) => `${it.name}${it.price != null ? ` (${money(it.price)})` : ""}: ${it.splitters.join(", ") || "nobody"}`)
        .join("; ");
      const owes = (s.owes ?? []).map((o) => `${o.name} ${money(o.amount)}`).join(", ");
      host
        .updateModelContext(
          `The user changed who had what in the card for split ${s.split_id}. Items now: ${items}. ` +
            `Each person owes: ${owes || "nothing yet"}. Call get_split before update_split so you don't undo this.`,
        )
        .catch(() => {});
    },
    [host],
  );

  // Saves queued assignments one at a time, then tells the model the result.
  const drain = useCallback(async () => {
    if (draining.current) return;
    draining.current = true;
    setSaving(true);
    let latest: Split | null = null;
    try {
      while (queue.current.size > 0) {
        const [index, splitters] = queue.current.entries().next().value!;
        queue.current.delete(index);
        const s = splitRef.current!;
        const result = await host.callTool("assign_item", {
          split_id: s.split_id,
          edit_token: editToken.current,
          item_index: index,
          item_name: s.items[index].name,
          // As the server last returned them, so it can refuse the change if
          // someone else has changed the item since.
          current_splitters: s.items[index].splitters,
          splitters,
        });
        latest = splitOf(result);
        if (latest) show(latest);
        setPending((p) => {
          if (queue.current.has(index)) return p;
          const { [index]: _, ...rest } = p;
          return rest;
        });
      }
      if (latest) tellModel(latest);
    } catch (err) {
      queue.current.clear();
      setPending({});
      setEditable(false);
      const message = err instanceof Error ? err.message : String(err);
      setNotice(
        message.includes("has changed")
          ? "This split was changed somewhere else, so that tap wasn't saved. Here's the latest version."
          : `Couldn't save: ${message}`,
      );
      await refresh();
    } finally {
      draining.current = false;
      setSaving(false);
    }
  }, [host, refresh, show, tellModel]);

  const assign = (index: number, splitters: string[]) => {
    setNotice("");
    queue.current.set(index, splitters);
    setPending((p) => ({ ...p, [index]: splitters }));
    void drain();
  };

  useEffect(() => {
    host.onToolInput = (args) => {
      toolArgs.current = args;
    };
    host.onToolResult = (result) => {
      const s = splitOf(result);
      if (result.isError || !s) {
        setState({ kind: "failed", message: textOf(result) || "Something went wrong." });
        return;
      }
      show(s);
      setState({ kind: "ready" });
      // create_split returns the edit token; an update_split card has it in
      // its arguments. A get_split card has none and stays read-only.
      const argToken = toolArgs.current.edit_token;
      editToken.current = s.edit_token ?? (typeof argToken === "string" ? argToken : "");
      if (editToken.current && host.capabilities.serverTools) void refresh();
    };
    host.onToolCancelled = () => setState({ kind: "failed", message: "Cancelled." });
    host.onHostContextChanged = applyHostContext;
    host.connect().then(applyHostContext, () => setState({ kind: "failed", message: "Couldn't connect to the chat." }));
  }, [host, refresh, show]);

  if (state.kind !== "ready" || !split) {
    return <p className="status">{state.kind === "ready" ? "Loading…" : state.message}</p>;
  }

  const itemSplitters = (i: number) => pending[i] ?? split.items[i].splitters;
  // Keep names in the split's order, whatever order they were tapped in.
  const ordered = (names: string[]) => split.splitters.filter((n) => names.includes(n));

  return (
    <div className="card">
      <header>
        <h1>{split.description || "Split"}</h1>
        {split.total != null && <p className="muted">Total {money(split.total)}</p>}
      </header>

      <section className="share">
        <div className="qr" aria-label="QR code of the split's link">
          <QRCode value={split.share_url} size={168} level="M" />
        </div>
        <div className="share-side">
          <p className="muted">Scan to see what you owe</p>
          <ul className={`owes${saving ? " stale" : ""}`}>
            {(split.owes ?? []).map((o) => (
              <li key={o.name}>
                <span>{o.name}</span>
                <b>{money(o.amount)}</b>
              </li>
            ))}
          </ul>
          <button className="primary" type="button" onClick={() => host.openLink(split.share_url)}>
            Open split
          </button>
        </div>
      </section>

      {split.items.length > 0 && split.splitters.length > 0 && (
        <section className="items">
          <h2>
            Who had what
            {editable && <span className="muted"> · {saving ? "saving…" : "tap names to change"}</span>}
          </h2>
          {split.items.map((item, i) => {
            const chosen = itemSplitters(i);
            const everyone = split.splitters.every((n) => chosen.includes(n));
            return (
              <div className="item" key={i}>
                <div className="item-head">
                  <span>{item.name}</span>
                  {item.price != null && <span className="muted">{money(item.price)}</span>}
                </div>
                <div className="chips">
                  {split.splitters.map((name) => {
                    const on = chosen.includes(name);
                    return (
                      <button
                        key={name}
                        type="button"
                        className="chip"
                        aria-pressed={on}
                        disabled={!editable}
                        onClick={() => assign(i, ordered(on ? chosen.filter((n) => n !== name) : [...chosen, name]))}
                      >
                        {name}
                      </button>
                    );
                  })}
                  {editable && split.splitters.length > 2 && (
                    <button type="button" className="chip all" onClick={() => assign(i, everyone ? [] : [...split.splitters])}>
                      {everyone ? "None" : "All"}
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </section>
      )}

      {(split.warnings ?? []).length > 0 && (
        <ul className="warnings">
          {split.warnings!.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      )}
      {notice && <p className="muted footnote">{notice}</p>}
    </div>
  );
}
