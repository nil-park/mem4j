import {
  chip,
  disclosure,
  el,
  formatCost,
  formatDuration,
  getJSON,
  plural,
  stateBadge,
  textBlock,
} from "./dom.js";
import { timestamp } from "./timezone.js";

export function runCard(run, api) {
  const { firstPrompt, lastPrompt } = run.section;
  const facts = [];
  if (run.model) {
    facts.push(
      firstPrompt === lastPrompt
        ? `prompt ${lastPrompt}`
        : `prompts ${firstPrompt}-${lastPrompt}`,
      run.model,
    );
    if (run.finishedAt)
      facts.push(
        formatDuration(new Date(run.finishedAt) - new Date(run.startedAt)),
      );
  } else facts.push("the model was not called");
  const card = el(
    "article",
    "card entry run",
    el(
      "header",
      "entry-header",
      el("strong", "", "Distillation"),
      stateBadge(run.state),
      timestamp(run.startedAt, "muted"),
      el("span", "muted", facts.join(" · ")),
      el("span", "cost", formatCost(run.costUsd)),
    ),
  );
  if (run.error) card.append(el("div", "row", chip(run.error, "error")));
  if (run.note) card.append(el("div", "row", run.note));
  for (const change of run.changes)
    card.append(el("div", "row", changeView(change)));
  if (run.model && !run.changes.length)
    card.append(el("div", "row muted", "No memory changed"));
  if (run.report)
    card.append(
      el(
        "div",
        "row",
        disclosure("Report of the model", () => textBlock(run.report)),
      ),
    );
  if (run.toolCalls)
    card.append(
      el(
        "div",
        "row",
        disclosure(plural(run.toolCalls, "tool call"), async () => {
          const { tools } = await getJSON(`${api}/runs/${run.name}/tools`);
          return el("div", "items", ...tools.map(toolView));
        }),
      ),
    );
  return card;
}

function changeView(change) {
  const box = el(
    "div",
    "change",
    el(
      "div",
      "",
      chip(change.tool, "tool-name"),
      " ",
      el("strong", "", change.name || "New memory"),
      " ",
      change.key && el("code", "muted", change.key),
    ),
    el("div", "", change.reason),
  );
  if (change.evidencePrompts?.length)
    box.append(
      el(
        "div",
        "evidence",
        el("span", "muted", "Evidence:"),
        ...change.evidencePrompts.map((number) => {
          const link = el("a", "", `prompt #${number}`);
          link.href = `#prompt-${number}`;
          return link;
        }),
      ),
    );
  if (change.status !== "ok")
    box.append(
      chip(
        "It is unknown whether this change was saved. Check the memory.",
        "error",
      ),
    );
  if (change.afterError)
    box.append(
      chip(
        `Saved, but the new contents could not be read: ${change.afterError}`,
        "warning",
      ),
    );
  if (change.fields.length)
    box.append(
      disclosure(change.fields.map(({ name }) => name).join(", "), () =>
        el("div", "", ...change.fields.map(fieldView)),
      ),
    );
  return box;
}

const fieldView = ({ name, lines }) =>
  el(
    "div",
    "",
    el("div", "muted", name),
    el("pre", "diff", ...lines.map(diffLine)),
  );

const diffLine = (line) =>
  el("span", line.startsWith("-") ? "removed" : "added", `${line}\n`);

function toolView(call) {
  const input =
    typeof call.arguments === "string"
      ? call.arguments
      : JSON.stringify(call.arguments, null, 2);
  const box = el(
    "div",
    "item tool",
    el(
      "div",
      "tool-line",
      chip(call.tool, "tool-name"),
      el("span", "muted", formatDuration(call.durationMs)),
    ),
    disclosure("Input", () => textBlock(input)),
  );
  if (call.output)
    box.append(disclosure("Output", () => textBlock(call.output)));
  if (call.error) box.append(chip(call.error, "error"));
  return box;
}
