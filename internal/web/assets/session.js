import {
  chip,
  disclosure,
  el,
  getJSON,
  harnessBadge,
  notice,
  plural,
  textBlock,
} from "./dom.js";
import { recallCard, recallRows } from "./recalls.js";
import { runCard } from "./runs.js";
import { timestamp } from "./timezone.js";
import { usageCard } from "./usage.js";

const promptsPerPage = 20;

let shownSession = new AbortController();

export async function showSession(view, harness, id) {
  shownSession.abort();
  shownSession = new AbortController();
  const { signal } = shownSession;
  document.title = `${id} - mem4j`;
  const api = `/api/sessions/${harness}/${id}`;
  view.replaceChildren(el("div", "muted", "Loading…"));
  let session;
  try {
    session = await getJSON(api);
    if (signal.aborted) return;
  } catch (error) {
    if (signal.aborted) return;
    view.replaceChildren(notice(error.message));
    return;
  }

  const refresh = el("button", "button", "Refresh");
  refresh.type = "button";
  refresh.addEventListener("click", () => showSession(view, harness, id));
  const back = el("a", "", "← Session History");
  back.href = "/";
  const timeline = el("div", "timeline");
  const more = el("div", "more");
  view.replaceChildren(
    el("div", "", back),
    el(
      "header",
      "page-header",
      harnessBadge(session.harness),
      el("h1", "mono", session.id),
      refresh,
    ),
    el(
      "dl",
      "session-facts",
      fact("Directory", session.workDirs.join(", ") || "-"),
      fact("Prompts", session.prompts.toLocaleString("en")),
      fact("Last saved", timestamp(session.savedAt)),
    ),
  );
  if (session.recallError)
    view.append(notice(`Could not load the recalls: ${session.recallError}`));
  if (session.runError)
    view.append(
      notice(`Could not load the distillation runs: ${session.runError}`),
    );
  if (session.usage.length) view.append(usageCard(session.usage));
  view.append(timeline, more);

  let shown = 0;
  // showMore stops after a page of prompts, or after the wanted prompt.
  function showMore(wanted) {
    let prompts = 0;
    let found = false;
    while (shown < session.timeline.length) {
      if (wanted ? found : prompts === promptsPerPage) break;
      const entry = session.timeline[shown++];
      if (entry.prompt) {
        prompts++;
        found = entry.prompt.number === wanted;
        timeline.append(promptCard(entry.prompt, api, session));
      } else if (entry.recall) timeline.append(recallCard(entry.recall));
      else timeline.append(runCard(entry.run, api));
    }
    more.replaceChildren();
    if (shown < session.timeline.length) {
      const button = el("button", "button", "Show earlier prompts");
      button.type = "button";
      button.addEventListener("click", () => showMore());
      more.append(button);
    }
  }
  showMore();

  function showLinkedPrompt() {
    const number = Number(location.hash.match(/^#prompt-(\d+)$/)?.[1]);
    if (!number) return;
    if (!document.getElementById(`prompt-${number}`)) showMore(number);
    document.getElementById(`prompt-${number}`)?.scrollIntoView();
  }
  window.addEventListener("hashchange", showLinkedPrompt, { signal });
  showLinkedPrompt();
}

const fact = (name, value) =>
  el("div", "", el("dt", "", name), el("dd", "", value));

function promptCard(prompt, api, session) {
  const card = el("article", "card entry");
  if (prompt.number) card.id = `prompt-${prompt.number}`;
  card.append(
    el(
      "header",
      "entry-header",
      el(
        "strong",
        "",
        prompt.number ? `Prompt #${prompt.number}` : "Before the first prompt",
      ),
      timestamp(prompt.time, "muted"),
    ),
  );
  if (prompt.text) card.append(el("div", "prompt-text", prompt.text));
  for (const recall of prompt.recalls) card.append(recallRows(recall));
  if (prompt.number && !prompt.recalls.length && !session.recallError)
    card.append(el("div", "row muted", "No recall record"));
  if (prompt.items.length) {
    const tools = prompt.items.filter((item) => item.kind === "tool_call");
    const label = tools.length
      ? `Response (${plural(tools.length, "tool call")})`
      : "Response";
    card.append(
      el(
        "div",
        "row",
        disclosure(label, () =>
          el("div", "items", ...prompt.items.map((i) => itemRow(i, api))),
        ),
      ),
    );
  }
  return card;
}

const itemNames = {
  shell: "Shell",
  message: "Message from another session",
  notification: "Notification",
  tool_result: "Tool result",
};

function itemRow(item, api) {
  if (item.kind === "tool_call" || item.kind === "tool_result")
    return toolRow(item, api);
  const row = el("div", `item ${item.kind}`);
  if (itemNames[item.kind]) row.append(chip(itemNames[item.kind]));
  row.append(item.html ? markdownBlock(item.html) : textBlock(item.text));
  return row;
}

function markdownBlock(html) {
  const block = el("div", "markdown");
  block.innerHTML = html;
  for (const link of block.querySelectorAll("a[href]")) {
    if (/^(https?:|mailto:)/i.test(link.getAttribute("href")))
      link.target = "_blank";
    else link.replaceWith(...link.childNodes); // a path on the PC of the session
  }
  return block;
}

function toolRow(item, api) {
  const load = (index, check) => async () => {
    const query = new URLSearchParams({ check });
    const { text } = await getJSON(`${api}/items/${index}?${query}`);
    return textBlock(text);
  };
  const size = (chars) => plural(chars, "character");
  const isCall = item.kind === "tool_call";
  const row = el(
    "div",
    "item tool",
    el(
      "div",
      "tool-line",
      chip(isCall ? item.tool : itemNames.tool_result, "tool-name"),
      el("span", "muted", item.text),
    ),
    disclosure(
      `${isCall ? "Input" : "Output"} (${size(item.chars ?? 0)})`,
      load(item.index, item.check),
    ),
  );
  if (item.resultCheck)
    row.append(
      disclosure(
        `Output (${size(item.resultChars ?? 0)})`,
        load(item.resultIndex, item.resultCheck),
      ),
    );
  return row;
}
