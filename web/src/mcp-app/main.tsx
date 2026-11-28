// The MCP App card: what the chat shows under a create_split, update_split or
// get_split call (see internal/server/mcp.go). Built by vite.mcp-app.config.ts.
import "./card.css";
import React from "react";
import * as ReactDOM from "react-dom/client";
import { Card } from "./Card";
import { Host } from "./host";

const host = new Host();
const root = document.getElementById("root")!;
ReactDOM.createRoot(root).render(<Card host={host} />);

// Tell the host how tall the card is, so its frame fits it.
let lastHeight = 0;
new ResizeObserver(() => {
  const height = Math.ceil(root.getBoundingClientRect().height);
  if (height !== lastHeight) {
    lastHeight = height;
    host.sizeChanged(height);
  }
}).observe(root);
