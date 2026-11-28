import "./styles/tailwind.css";
import React from "react";
import { App } from "./App";
import * as ReactDOM from "react-dom/client";
import { configure } from "mobx";

configure({
  enforceActions: "always",
  computedRequiresReaction: true,
  reactionRequiresObservable: true,
  observableRequiresReaction: true,
  disableErrorBoundaries: true,
});

const root = ReactDOM.createRoot(document.getElementById("react")!);
root.render(<App />);
