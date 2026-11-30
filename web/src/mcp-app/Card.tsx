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

// How long to wait after a tap before saving, so that a run of taps is saved
// in one call. The card shows each tap at once, so this delay isn't felt.
const SAVE_DELAY_MS = 500;

const round2 = (n: number) => Math.round(n * 100) / 100;

// What each person owes, worked out as the server does (Summarize in
// internal/splits/data.go), so the card can show it before the server confirms.
function owesOf(s: Split): { name: string; amount: number }[] {
  const shares = new Map<string, number>();
  let subtotal = 0;
  for (const it of s.items) {
    if (it.price == null || it.splitters.length === 0) continue;
    subtotal += it.price;
    for (const n of it.splitters) shares.set(n, (shares.get(n) ?? 0) + it.price / it.splitters.length);
  }
  subtotal = round2(subtotal);
  if (s.total == null || subtotal === 0) return [];
  return s.splitters.map((name) => ({ name, amount: round2(((shares.get(name) ?? 0) * s.total!) / subtotal) }));
}

// How far a touch may move and still count as a tap rather than a scroll.
const TAP_SLOP_PX = 10;

// A button that acts as soon as a touch lifts, rather than waiting for the
// click the browser makes of it: on phones, a quick tap on a neighbouring
// button often gets no click at all (the browser takes the two taps for one
// gesture), though it always gets its pointer events. The click that may
// still follow a handled touch is ignored. Mouse and keyboard use the click.
function TapButton({
  onTap,
  ...props
}: { onTap: () => void } & Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, "onClick">) {
  const touch = useRef<{ id: number; x: number; y: number } | null>(null);
  // Clicks still to ignore: one per handled touch, until a while after the last.
  const skip = useRef({ clicks: 0, until: 0 });
  return (
    <button
      type="button"
      {...props}
      onPointerDown={(e) => {
        touch.current = e.pointerType === "mouse" ? null : { id: e.pointerId, x: e.clientX, y: e.clientY };
      }}
      onPointerCancel={() => {
        touch.current = null; // The browser took the touch over, e.g. to scroll.
      }}
      onPointerUp={(e) => {
        const t = touch.current;
        touch.current = null;
        if (props.disabled || !t || t.id !== e.pointerId || Math.hypot(e.clientX - t.x, e.clientY - t.y) > TAP_SLOP_PX) {
          return;
        }
        skip.current = { clicks: skip.current.clicks + 1, until: e.timeStamp + 800 };
        onTap();
      }}
      onClick={(e) => {
        // The click a touch we've handled turns into, if the browser sends it.
        const s = skip.current;
        if (s.clicks > 0 && e.timeStamp < s.until) {
          s.clicks--;
          return;
        }
        s.clicks = 0;
        onTap();
      }}
    />
  );
}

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
  const [notice, setNotice] = useState("");
  // The card can edit but couldn't load the latest split, so it waits for a retry.
  const [loadFailed, setLoadFailed] = useState(false);

  const splitRef = useRef<Split | null>(null);
  const toolArgs = useRef<Record<string, unknown>>({});
  const editToken = useRef("");
  // Assignments not yet sent, by item index.
  const queue = useRef(new Map<number, string[]>());
  const timer = useRef<number | undefined>(undefined);
  // The save in progress, if any.
  const saving = useRef<Promise<void> | null>(null);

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
      setLoadFailed(false);
    } catch {
      setEditable(false);
      setLoadFailed(true);
      setNotice("Couldn't load the latest version of this split, so it can't be changed here for now.");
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

  // Sends every queued assignment in one call. Taps made while it's saving
  // wait for it, then go in the next call.
  const flush = useCallback(async (): Promise<void> => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    if (saving.current || queue.current.size === 0) return;
    const s = splitRef.current!;
    const batch = [...queue.current];
    queue.current.clear();

    const save = (async () => {
      try {
        const latest = splitOf(
          await host.callTool("assign_items", {
            split_id: s.split_id,
            edit_token: editToken.current,
            changes: batch.map(([index, splitters]) => ({
              item_index: index,
              item_name: s.items[index].name,
              // As the server last returned them, so it can refuse the change
              // if someone else has changed the item since.
              current_splitters: s.items[index].splitters,
              splitters,
            })),
          }),
        );
        if (!latest) throw new Error("assign_items returned no split");
        show(latest);
        // Items tapped again since are still unconfirmed. (Worked out now:
        // the next save empties the queue before React runs the updater.)
        const saved = new Set(batch.map(([index]) => index).filter((index) => !queue.current.has(index)));
        setPending((p) => Object.fromEntries(Object.entries(p).filter(([i]) => !saved.has(+i))));
        // Once the taps have all been saved.
        if (queue.current.size === 0) tellModel(latest);
      } catch (err) {
        // Undo every unsaved tap (including ones made during this save) and
        // show the split as the server has it: a save that timed out may still
        // have gone through. Editing resumes once that has loaded.
        window.clearTimeout(timer.current);
        timer.current = undefined;
        queue.current.clear();
        setPending({});
        setEditable(false);
        const message = err instanceof Error ? err.message : String(err);
        setNotice(
          message.includes("has changed")
            ? "This split was changed somewhere else, so those taps weren't saved. Here's the latest version."
            : `Couldn't save those taps (${message}), so they've been undone. Here's the split as saved.`,
        );
        await refresh();
      }
    })();
    saving.current = save;
    await save;
    saving.current = null;
    // Taps made while saving, unless more are still coming.
    if (queue.current.size > 0 && timer.current === undefined) await flush();
  }, [host, refresh, show, tellModel]);

  // Saves everything now, e.g. before the card goes away.
  const settle = useCallback(async () => {
    for (let i = 0; i < 5 && (saving.current || queue.current.size > 0); i++) {
      await (saving.current ?? flush());
    }
  }, [flush]);

  const assign = (index: number, splitters: string[]) => {
    setNotice("");
    queue.current.set(index, splitters);
    setPending((p) => ({ ...p, [index]: splitters }));
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => void flush(), SAVE_DELAY_MS);
  };

  useEffect(() => {
    const onHide = () => {
      if (document.visibilityState === "hidden") void flush();
    };
    document.addEventListener("visibilitychange", onHide);
    host.onTeardown = settle;
    return () => document.removeEventListener("visibilitychange", onHide);
  }, [host, flush, settle]);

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

  // The split as the user sees it: with the taps the server hasn't confirmed.
  const unsaved = Object.keys(pending).length > 0;
  const items = split.items.map((it, i) => (i in pending ? { ...it, splitters: pending[i] } : it));
  const owes = unsaved ? owesOf({ ...split, items }) : (split.owes ?? []);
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
          <ul className="owes">
            {owes.map((o) => (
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
            {editable && <span className="muted"> · {unsaved ? "saving…" : "tap names to change"}</span>}
          </h2>
          {items.map((item, i) => {
            const chosen = item.splitters;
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
                      <TapButton
                        key={name}
                        className="chip"
                        aria-pressed={on}
                        disabled={!editable}
                        onTap={() => assign(i, ordered(on ? chosen.filter((n) => n !== name) : [...chosen, name]))}
                      >
                        {name}
                      </TapButton>
                    );
                  })}
                  {editable && split.splitters.length > 2 && (
                    <TapButton className="chip all" onTap={() => assign(i, everyone ? [] : [...split.splitters])}>
                      {everyone ? "None" : "All"}
                    </TapButton>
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
      {notice && (
        <p className="muted footnote">
          {notice}
          {loadFailed && (
            <>
              {" "}
              <button
                type="button"
                className="link"
                onClick={() => {
                  setNotice("");
                  void refresh();
                }}
              >
                Try again
              </button>
            </>
          )}
        </p>
      )}
    </div>
  );
}
