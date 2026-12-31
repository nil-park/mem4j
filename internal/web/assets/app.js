import { showSession } from "./session.js";
import { showSessions } from "./sessions.js";

const view = document.getElementById("view");

function route() {
  const [, folder, harness, id] = location.pathname.split("/");
  if (folder === "sessions") showSession(view, harness, id);
  else showSessions(view);
}

route();
