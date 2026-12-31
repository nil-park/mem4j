// Shared helpers. All text from the server goes through textContent.

export function el(tag, className, ...children) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  element.append(...children.filter((child) => child != null));
  return element;
}

export async function getJSON(url) {
  // IAP answers an expired login with an error instead of a redirect to the
  // login page when it sees this header.
  const response = await fetch(url, {
    headers: { "X-Requested-With": "XMLHttpRequest" },
  });
  if (!response.headers.get("Content-Type")?.includes("application/json"))
    throw new Error("Unexpected answer. Reload the page to sign in again.");
  const body = await response.json();
  if (!response.ok) throw new Error(body.error);
  return body;
}

const pad = (n) => String(n).padStart(2, "0");

export function formatTime(value) {
  const at = new Date(value);
  if (!value || isNaN(at)) return "";
  const date = [at.getFullYear(), pad(at.getMonth() + 1), pad(at.getDate())];
  const time = [at.getHours(), at.getMinutes(), at.getSeconds()].map(pad);
  return `${date.join("-")} ${time.join(":")}`;
}

export function formatDuration(ms) {
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)}s`;
  const seconds = Math.round(ms / 1000);
  return `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

export const formatCost = (usd) => (usd ? `$${usd.toFixed(4)}` : "");

export const plural = (count, noun) =>
  `${count.toLocaleString("en")} ${noun}${count === 1 ? "" : "s"}`;

export const notice = (text) => el("div", "notice", text);

const harnessNames = { claude: "Claude Code", codex: "Codex", agy: "agy" };
const harnessIcons = {
  claude: "claude-icon.svg",
  codex: "codex-icon.svg",
  agy: "agy-icon.png",
};

export function harnessBadge(harness) {
  const icon = el("img");
  icon.src = `/assets/${harnessIcons[harness]}`;
  icon.alt = "";
  return el("span", `harness ${harness}`, icon, harnessNames[harness]);
}

const stateNames = {
  done: "Done",
  waiting: "Waiting",
  running: "Running",
  failed: "Failed",
  stopped: "Stopped",
};

export const stateBadge = (state) =>
  el("span", `state ${state}`, stateNames[state]);

export const chip = (text, className = "") =>
  el("span", `chip ${className}`, text);

// disclosure adds nodes on the first opening, so that a closed one costs
// nothing. build can be async.
export function disclosure(label, build) {
  const box = el("details", "disclosure", el("summary", "", label));
  let state = "new";
  box.addEventListener("toggle", async () => {
    if (!box.open || state !== "new") return;
    state = "loading";
    const content = el("div", "muted", "Loading…");
    box.replaceChildren(box.firstChild, content);
    try {
      content.replaceWith(await build());
      state = "done";
    } catch (error) {
      content.replaceWith(notice(error.message));
      state = "new"; // Opening it again retries.
    }
  });
  return box;
}

export const textBlock = (text) => el("pre", "text", text);
