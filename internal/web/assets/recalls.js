import {
  chip,
  disclosure,
  el,
  formatCost,
  formatDuration,
  textBlock,
} from "./dom.js";
import { timestamp } from "./timezone.js";

const shownDropped = 5;

// recallCard shows a recall without a prompt in the conversation.
export function recallCard(recall) {
  return el(
    "article",
    "card entry",
    el(
      "header",
      "entry-header",
      el("strong", "", recallTitle(recall)),
      timestamp(recall.time, "muted"),
    ),
    recallRows(recall),
  );
}

function recallTitle({ inject, pending }) {
  if (!inject)
    return pending ? "Prompt in progress" : "No injection record yet";
  if (inject.hookEvent === "SessionStart") return "Session start";
  return "Prompt not in the conversation";
}

export function recallRows(recall) {
  const { query, decision, inject } = recall;
  const rows = el("div", "recall");
  if (query) rows.append(recordRow("query", query, queryDetails));
  if (decision) rows.append(recordRow("decision", decision, decisionDetails));
  else if (query) rows.append(el("div", "row muted", "No decision record"));
  if (inject) rows.append(recordRow("inject", inject, injectDetails));
  else
    rows.append(
      el("div", "row muted", "The injected text appears after the turn ends"),
    );
  return rows;
}

// Without a body, details shows only the plain fields.
function recordRow(name, record, details) {
  const facts = [];
  if (record.model) facts.push(record.model);
  if (record.ms || record.durationMs)
    facts.push(formatDuration(record.ms || record.durationMs));
  if (record.tokens) {
    const { input, cacheRead, output } = record.tokens;
    facts.push(`${(input + cacheRead).toLocaleString("en")} tokens in`);
    if (output) facts.push(`${output.toLocaleString("en")} out`);
  }
  const content = el("div", "record");
  const line = el("div", "facts");
  content.append(line);
  details(record, content, facts);
  if (!record.body) {
    content.append(chip("The contents could not be decrypted", "error"));
    if (record.failed) content.append(" ", chip("Failed", "error"));
  } else if (record.body.error)
    content.append(chip(record.body.error, "error"));
  line.textContent = facts.join(" · ");
  return el(
    "div",
    "row record-row",
    el("span", `badge ${name}`, name),
    content,
    el("span", "cost", formatCost(record.costUsd)),
  );
}

function queryDetails({ body }, content) {
  if (!body) return;
  const entities = body.entities ?? [];
  const terms = body.terms ?? [];
  if (entities.length)
    content.append(el("div", "chips", ...entities.map((name) => chip(name))));
  if (terms.length)
    content.append(
      el("ul", "terms", ...terms.map((term) => el("li", "", term))),
    );
  if (!entities.length && !terms.length && !body.error)
    content.append(el("div", "muted", "Nothing more to look up"));
}

function decisionDetails({ body, threshold }, content, facts) {
  if (!body) {
    facts.push(`threshold ${threshold}`);
    return;
  }
  const kept = body.kept ?? [];
  const dropped = body.dropped ?? [];
  facts.push(
    `kept ${kept.length} of ${kept.length + dropped.length} (threshold ${threshold})`,
  );
  const rows = (memories, className) =>
    memories.map((memory) => memoryRow(memory, threshold, className));
  content.append(
    ...rows(kept, "kept"),
    ...rows(dropped.slice(0, shownDropped), "dropped"),
  );
  const rest = dropped.slice(shownDropped);
  if (rest.length)
    content.append(
      disclosure(`${rest.length} more dropped`, () =>
        el("div", "", ...rows(rest, "dropped")),
      ),
    );
}

function memoryRow({ key, title, score }, threshold, className) {
  const separator = key.indexOf(":");
  const name = el(
    "span",
    "",
    title || key.slice(separator + 1),
    " ",
    el("span", "muted", key.slice(0, separator)),
  );
  name.title = key;
  const track = el("span", "track");
  if (score != null) {
    const fill = el("span", "fill");
    fill.style.width = `${score * 100}%`;
    const limit = el("span", "limit");
    limit.style.left = `${threshold * 100}%`;
    track.append(fill, limit);
  }
  return el(
    "div",
    `memory ${className}`,
    track,
    el("span", "score", score == null ? "-" : score.toFixed(2)),
    name,
  );
}

function injectDetails(record, content, facts) {
  facts.unshift(record.hookEvent);
  const text = record.body?.text;
  if (text) facts.push(`${[...text].length.toLocaleString("en")} characters`);
  const flags = [];
  if (record.cancelled) flags.push(chip("Not in the conversation", "warning"));
  if (record.instructionsOmitted)
    flags.push(
      chip("Instructions left out because of their length", "warning"),
    );
  if (record.cutFile)
    flags.push(
      chip("Cut by the harness", "warning"),
      record.cutFileOpened
        ? chip("Full text opened by the agent", "good")
        : chip("Full text not opened by the agent", "error"),
    );
  if (flags.length) content.append(el("div", "chips", ...flags));
  if (text) content.append(disclosure("Injected text", () => textBlock(text)));
  else if (record.body && !record.body.error)
    content.append(el("div", "muted", "Nothing injected"));
}
