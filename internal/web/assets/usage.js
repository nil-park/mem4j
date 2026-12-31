import { el, formatDuration } from "./dom.js";

const compact = new Intl.NumberFormat("en", {
  notation: "compact",
  maximumFractionDigits: 1,
});

const columns = [
  "Category",
  "Input",
  "Cache write",
  "Cache read",
  "Output",
  "API price estimate (USD)",
  "Latency p50",
  "Latency p90",
];

export function usageCard(rows) {
  const notes = ["The main session is not included."];
  if (rows.some(({ name }) => name === "Query"))
    notes.unshift("Query and Decision cover the last 30 days.");
  const table = el(
    "table",
    "table usage",
    el("thead", "", el("tr", "", ...columns.map((name) => el("th", "", name)))),
    el("tbody", "", ...rows.map(usageRow)),
  );
  return el(
    "section",
    "card",
    el("div", "table-wrap", table),
    el("div", "row muted", notes.join(" ")),
  );
}

function usageRow({ name, tokens, costUsd, latencyP50Ms, latencyP90Ms }) {
  const latency = (ms) => (ms ? formatDuration(ms) : "-");
  return el(
    "tr",
    name === "Total" ? "total" : "",
    el("th", "", name),
    ...[
      compact.format(tokens.input),
      compact.format(tokens.cacheWrite),
      compact.format(tokens.cacheRead),
      compact.format(tokens.output),
      `$${costUsd.toFixed(4)}`,
      latency(latencyP50Ms),
      latency(latencyP90Ms),
    ].map((text) => el("td", "mono", text)),
  );
}
