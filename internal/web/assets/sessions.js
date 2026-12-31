import { el, getJSON, harnessBadge, notice, stateBadge } from "./dom.js";
import { timestamp } from "./timezone.js";

export async function showSessions(view) {
  document.title = "Session History - mem4j";
  const count = el("span", "muted");
  const refresh = el("button", "button", "Refresh");
  refresh.type = "button";
  refresh.addEventListener("click", () => showSessions(view));
  const cycle = el("div");
  const rows = el("tbody");
  const more = el("div", "more");
  view.replaceChildren(
    el(
      "header",
      "page-header",
      el("h1", "", "Session History"),
      count,
      refresh,
    ),
    cycle,
    el(
      "div",
      "card table-wrap",
      el(
        "table",
        "table sessions",
        el(
          "thead",
          "",
          el(
            "tr",
            "",
            ...[
              "Harness",
              "Directory",
              "Session",
              "Last saved",
              "Prompts",
              "Distillation",
            ].map((name) => el("th", "", name)),
          ),
        ),
        rows,
      ),
    ),
    more,
  );
  showCycleFailure(cycle);

  async function load() {
    more.replaceChildren(el("span", "muted", "Loading…"));
    try {
      const page = await getJSON(
        `/api/sessions?offset=${rows.children.length}`,
      );
      rows.append(...page.sessions.map(sessionRow));
      count.textContent = `${rows.children.length} of ${page.total}`;
      more.replaceChildren();
      if (page.sessions.length && rows.children.length < page.total) {
        const button = el("button", "button", "Show more");
        button.type = "button";
        button.addEventListener("click", load);
        more.append(button);
      }
    } catch (error) {
      more.replaceChildren(notice(error.message));
    }
  }
  await load();
}

function sessionRow(session) {
  const directory = el(
    "span",
    "",
    session.workDirs.map((dir) => dir.split(/[\\/]/).pop()).join(", ") || "-",
  );
  directory.title = session.workDirs.join("\n");
  const link = el("a", "mono", session.id);
  link.href = `/sessions/${session.harness}/${session.id}`;
  return el(
    "tr",
    "",
    el("td", "", harnessBadge(session.harness)),
    el("td", "", directory),
    el("td", "", link),
    el("td", "nowrap", timestamp(session.savedAt)),
    el("td", "number", String(session.prompts)),
    el("td", "", stateBadge(session.distilled)),
  );
}

async function showCycleFailure(box) {
  try {
    const { last } = await getJSON("/api/cycle");
    if (!last?.error) return;
    box.replaceChildren(
      el(
        "div",
        "notice",
        el(
          "strong",
          "",
          "The last distillation cycle failed at ",
          timestamp(last.time),
          ".",
        ),
        el("div", "", last.error),
        el(
          "div",
          "",
          "Check the ChatGPT login with ",
          el("code", "", "mem4j siwc status"),
          ", and sign in again with ",
          el("code", "", "mem4j siwc login"),
          ".",
        ),
      ),
    );
  } catch (error) {
    box.replaceChildren(
      notice(`Could not check the last distillation cycle: ${error.message}`),
    );
  }
}
