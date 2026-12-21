(function () {
  "use strict";

  const PAGE_SIZE = 20;
  let visibleTurns = PAGE_SIZE;
  let latestState = null;

  const expandedInjects = new Set();
  const injectBodyCache = new Map();
  const injectErrorMap = new Map();
  const injectLoadingSet = new Set();

  let activeSession = null;
  let activeEventSource = null;
  let navigationVersion = 0;
  let listRequestVersion = 0;

  const listViewEl = document.getElementById("session-list-view");
  const detailViewEl = document.getElementById("session-detail-view");
  const sessionListEl = document.getElementById("session-list");
  const sessionCountEl = document.getElementById("session-count");
  const listErrorEl = document.getElementById("session-list-error");
  const refreshEl = document.getElementById("refresh-sessions");
  const backEl = document.getElementById("back-to-sessions");
  const sessionMetaEl = document.getElementById("session-meta");
  const liveStatusEl = document.getElementById("live-status");
  const liveLabelEl = document.getElementById("live-label");
  const summaryBodyEl = document.getElementById("summary-body");
  const ratioValueEl = document.getElementById("ratio-value");
  const timelineEl = document.getElementById("timeline");
  const loadMoreWrapEl = document.getElementById("load-more-wrap");
  const loadMoreBtnEl = document.getElementById("load-more-btn");

  loadMoreBtnEl.addEventListener("click", function () {
    visibleTurns += PAGE_SIZE;
    if (latestState) {
      renderTimeline(latestState.turns || []);
    }
  });

  function formatNumber(n) {
    if (!n) return "0";
    if (n >= 1_000_000) return (n / 1_000_000).toFixed(1) + "M";
    if (n >= 1_000) return (n / 1_000).toFixed(1) + "k";
    return String(n);
  }

  function formatCost(v) {
    if (v === null || v === undefined) return "";
    return "$" + Number(v).toFixed(4);
  }

  function formatMs(ms) {
    if (ms === null || ms === undefined) return "-";
    if (ms < 1000) return ms + "ms";
    const secs = ms / 1000;
    if (secs < 60) return secs.toFixed(1) + "s";
    const mins = Math.floor(secs / 60);
    const rem = Math.floor(secs % 60);
    return mins + "m " + rem + "s";
  }

  function formatLocalTime(iso) {
    if (!iso) return "-";
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    return d.toLocaleTimeString([], {
      hour: "numeric",
      minute: "2-digit",
      second: "2-digit",
    });
  }

  function createEl(tag, className, text) {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (text !== undefined && text !== null) el.textContent = text;
    return el;
  }

  function renderMeta(state) {
    sessionMetaEl.replaceChildren();
    const pairs = [
      ["Session:", state.sessionId || "-"],
      ["CWD:", state.cwd || "-"],
      ["Model:", state.model || "-"],
      ["Started:", formatLocalTime(state.startedAt)],
      ["Last:", formatLocalTime(state.lastAt)],
    ];
    for (const [label, val] of pairs) {
      const wrap = createEl("span", "meta-item");
      wrap.appendChild(createEl("span", "meta-label", label));
      wrap.appendChild(createEl("span", "meta-val", val));
      sessionMetaEl.appendChild(wrap);
    }
  }

  function renderSummary(summary) {
    summaryBodyEl.replaceChildren();
    const rows = (summary && summary.rows) || [];
    for (const row of rows) {
      const tr = createEl("tr", row.category === "total" ? "total-row" : "");
      const t = row.tokens || {};
      const cells = [
        [row.label, "col-left"],
        [formatNumber(t.input), ""],
        [formatNumber(t.cacheWrite5m), ""],
        [formatNumber(t.cacheWrite1h), ""],
        [formatNumber(t.cacheRead), ""],
        [formatNumber(t.output), ""],
        [formatCost(row.costUsd), ""],
        [formatMs(row.latencyP50Ms), ""],
        [formatMs(row.latencyP90Ms), ""],
      ];
      for (const [text, cls] of cells) {
        tr.appendChild(createEl("td", cls, text));
      }
      summaryBodyEl.appendChild(tr);
    }

    ratioValueEl.classList.remove("warn", "high");
    const ratio = summary ? summary.backgroundMainRatio : null;
    if (ratio === null || ratio === undefined) {
      ratioValueEl.textContent = "-";
    } else {
      ratioValueEl.textContent = Number(ratio).toFixed(1) + " %";
      if (ratio >= 100) {
        ratioValueEl.classList.add("high");
      } else if (ratio >= 30) {
        ratioValueEl.classList.add("warn");
      }
    }
  }

  function formatItemMessage(item) {
    if (item.event === "claude-post-tool-use") {
      if (item.count > 1) {
        return (
          item.message +
          " \u00d7" +
          item.count +
          " (mean " +
          formatMs(item.durationMs) +
          ")"
        );
      }
      return item.message + " (" + formatMs(item.durationMs) + ")";
    }
    return item.message || "";
  }

  function fetchInjectBody(id) {
    if (injectBodyCache.has(id) || injectLoadingSet.has(id)) {
      return;
    }
    injectLoadingSet.add(id);
    injectErrorMap.delete(id);
    const session = activeSession;
    const version = navigationVersion;
    function isCurrent() {
      return session === activeSession && version === navigationVersion;
    }
    fetch(
      "/api/inject/" +
        encodeURIComponent(id) +
        "?session=" +
        encodeURIComponent(session),
    )
      .then(function (resp) {
        if (!resp.ok) {
          throw new Error("HTTP " + resp.status);
        }
        return resp.text();
      })
      .then(function (text) {
        if (!isCurrent()) return;
        injectBodyCache.set(id, text);
        injectErrorMap.delete(id);
      })
      .catch(function (err) {
        if (!isCurrent()) return;
        const detail = err && err.message ? err.message : "network error";
        injectErrorMap.set(id, "Failed to load body (" + detail + ")");
      })
      .finally(function () {
        if (!isCurrent()) return;
        injectLoadingSet.delete(id);
        if (latestState) {
          renderTimeline(latestState.turns || []);
        }
      });
  }

  function formatInjectToggleLabel(item, expanded) {
    if (expanded) {
      return "Hide";
    }
    if (item.injectLen > 0) {
      return "Show (" + formatNumber(item.injectLen) + " chars)";
    }
    return "Show";
  }

  function renderTimeline(turns) {
    timelineEl.replaceChildren();
    if (!turns || turns.length === 0) {
      timelineEl.appendChild(
        createEl("div", "card empty-state", "No events recorded yet."),
      );
      loadMoreWrapEl.classList.add("hidden");
      return;
    }

    const slice = turns.slice(0, visibleTurns);
    for (const group of slice) {
      const card = createEl("article", "turn-card");
      const header = createEl("header", "turn-header");
      const title = group.turn > 0 ? "Prompt #" + group.turn : "Session";
      header.appendChild(createEl("span", "turn-title", title));
      header.appendChild(
        createEl("span", "turn-time", formatLocalTime(group.timestamp)),
      );
      if (group.text) {
        header.appendChild(
          createEl("span", "turn-prompt", '"' + group.text + '"'),
        );
      }
      card.appendChild(header);

      const list = createEl("div", "turn-items");
      const items = group.items || [];
      for (const item of items) {
        const row = createEl("div", "item-row");
        row.appendChild(
          createEl("span", "item-time", formatLocalTime(item.timestamp)),
        );
        const badge = item.badge || "hook";
        row.appendChild(createEl("span", "badge badge-" + badge, badge));
        const modeCls = item.mode === "async" ? "item-mode async" : "item-mode";
        row.appendChild(createEl("span", modeCls, item.mode || "sync"));

        const msgEl = createEl("span", "item-msg", formatItemMessage(item));
        if (item.injectId) {
          const injectId = item.injectId;
          const expanded = expandedInjects.has(injectId);
          const btn = createEl(
            "button",
            "inject-toggle",
            formatInjectToggleLabel(item, expanded),
          );
          btn.type = "button";
          btn.setAttribute("aria-expanded", expanded ? "true" : "false");
          btn.addEventListener("click", function () {
            if (expandedInjects.has(injectId)) {
              expandedInjects.delete(injectId);
            } else {
              expandedInjects.add(injectId);
              if (!injectBodyCache.has(injectId)) {
                fetchInjectBody(injectId);
              }
            }
            if (latestState) {
              renderTimeline(latestState.turns || []);
            }
          });
          msgEl.appendChild(btn);
        }
        row.appendChild(msgEl);
        row.appendChild(
          createEl("span", "item-cost cost-" + badge, formatCost(item.costUsd)),
        );
        list.appendChild(row);

        if (item.injectId && expandedInjects.has(item.injectId)) {
          const bodyWrap = createEl("div", "inject-body-wrap");
          if (injectBodyCache.has(item.injectId)) {
            bodyWrap.appendChild(
              createEl(
                "pre",
                "inject-body",
                injectBodyCache.get(item.injectId),
              ),
            );
          } else if (injectErrorMap.has(item.injectId)) {
            bodyWrap.appendChild(
              createEl(
                "div",
                "inject-error",
                injectErrorMap.get(item.injectId),
              ),
            );
          } else {
            bodyWrap.appendChild(
              createEl("div", "inject-loading", "Loading..."),
            );
          }
          list.appendChild(bodyWrap);
        }
      }
      card.appendChild(list);
      timelineEl.appendChild(card);
    }

    const remaining = turns.length - slice.length;
    if (remaining > 0) {
      loadMoreBtnEl.textContent =
        "Load older prompts (" + remaining + " remaining)";
      loadMoreWrapEl.classList.remove("hidden");
    } else {
      loadMoreWrapEl.classList.add("hidden");
    }
  }

  function render(state) {
    latestState = state;
    if (state.sessionId) {
      document.title = "mem4j view - " + state.sessionId;
    }
    renderMeta(state);
    renderSummary(state.summary);
    renderTimeline(state.turns || []);
  }

  function connectSSE(session) {
    const es = new EventSource(
      "/events?session=" + encodeURIComponent(session),
    );
    activeEventSource = es;
    es.onopen = function () {
      if (activeEventSource !== es) return;
      liveStatusEl.classList.remove("error");
      liveStatusEl.classList.add("connected");
      liveLabelEl.textContent = "Live";
    };
    es.addEventListener("state", function (ev) {
      if (activeEventSource !== es) return;
      try {
        const data = JSON.parse(ev.data);
        render(data);
      } catch (_err) {
        // Ignore malformed payloads.
      }
    });
    es.onerror = function () {
      if (activeEventSource !== es) return;
      liveStatusEl.classList.remove("connected");
      liveStatusEl.classList.add("error");
      liveLabelEl.textContent = "Reconnecting";
    };
  }

  function formatLocalDateTime(iso) {
    if (!iso) return "-";
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return "-";
    return date.toLocaleString([], {
      dateStyle: "medium",
      timeStyle: "medium",
    });
  }

  function navigate(event, href) {
    if (
      event.button !== 0 ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey ||
      event.altKey
    )
      return;
    event.preventDefault();
    history.pushState(null, "", href);
    showCurrentView();
  }

  function createHarnessLogo(harness) {
    if (harness === "agy") {
      const img = document.createElement("img");
      img.src = "/agy-icon.png";
      img.alt = "";
      img.className = "harness-logo";
      img.width = 18;
      img.height = 18;
      img.decoding = "async";
      return img;
    }
    const svgNS = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(svgNS, "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("class", "harness-logo");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("focusable", "false");
    const path = document.createElementNS(svgNS, "path");
    path.setAttribute("fill", "currentColor");

    switch (harness) {
      case "claude":
        path.setAttribute(
          "d",
          "m4.714 15.956l4.718-2.648l.079-.23l-.08-.128h-.23l-.79-.048l-2.695-.073l-2.337-.097l-2.265-.122l-.57-.121l-.535-.704l.055-.353l.48-.321l.685.06l1.518.104l2.277.157l1.651.098l2.447.255h.389l.054-.158l-.133-.097l-.103-.098l-2.356-1.596l-2.55-1.688l-1.336-.972l-.722-.491L2 6.223l-.158-1.008l.656-.722l.88.06l.224.061l.893.686l1.906 1.476l2.49 1.833l.364.304l.146-.104l.018-.072l-.164-.274l-1.354-2.446l-1.445-2.49l-.644-1.032l-.17-.619a3 3 0 0 1-.103-.729L6.287.133L6.7 0l.995.134l.42.364l.619 1.415L9.735 4.14l1.555 3.03l.455.898l.243.832l.09.255h.159V9.01l.127-1.706l.237-2.095l.23-2.695l.08-.76l.376-.91l.747-.492l.583.28l.48.685l-.067.444l-.286 1.851l-.558 2.903l-.365 1.942h.213l.243-.242l.983-1.306l1.652-2.064l.728-.82l.85-.904l.547-.431h1.032l.759 1.129l-.34 1.166l-1.063 1.347l-.88 1.142l-1.263 1.7l-.79 1.36l.074.11l.188-.02l2.853-.606l1.542-.28l1.84-.315l.832.388l.09.395l-.327.807l-1.967.486l-2.307.462l-3.436.813l-.043.03l.049.061l1.548.146l.662.036h1.62l3.018.225l.79.522l.473.638l-.08.485l-1.213.62l-1.64-.389l-3.825-.91l-1.31-.329h-.183v.11l1.093 1.068l2.003 1.81l2.508 2.33l.127.578l-.321.455l-.34-.049l-2.204-1.657l-.85-.747l-1.925-1.62h-.127v.17l.443.649l2.343 3.521l.122 1.08l-.17.353l-.607.213l-.668-.122l-1.372-1.924l-1.415-2.168l-1.141-1.943l-.14.08l-.674 7.254l-.316.37l-.728.28l-.607-.461l-.322-.747l.322-1.476l.388-1.924l.316-1.53l.285-1.9l.17-.632l-.012-.042l-.14.018l-1.432 1.967l-2.18 2.945l-1.724 1.845l-.413.164l-.716-.37l.066-.662l.401-.589l2.386-3.036l1.439-1.882l.929-1.086l-.006-.158h-.055L4.138 18.56l-1.13.146l-.485-.456l.06-.746l.231-.243l1.907-1.312Z",
        );
        break;
      case "codex":
        path.setAttribute(
          "d",
          "M22.2819 9.8211a5.9847 5.9847 0 0 0-.5157-4.9108 6.0462 6.0462 0 0 0-6.5098-2.9A6.0651 6.0651 0 0 0 4.9807 4.1818a5.9847 5.9847 0 0 0-3.9977 2.9 6.0462 6.0462 0 0 0 .7427 7.0966 5.98 5.98 0 0 0 .511 4.9107 6.051 6.051 0 0 0 6.5146 2.9001A5.9847 5.9847 0 0 0 13.2599 24a6.0557 6.0557 0 0 0 5.7718-4.2058 5.9894 5.9894 0 0 0 3.9977-2.9001 6.0557 6.0557 0 0 0-.7475-7.0729zm-9.022 12.6081a4.4755 4.4755 0 0 1-2.8764-1.0408l.1419-.0804 4.7783-2.7582a.7948.7948 0 0 0 .3927-.6813v-6.7369l2.02 1.1686a.071.071 0 0 1 .038.052v5.5826a4.504 4.504 0 0 1-4.4945 4.4944zm-9.6607-4.1254a4.4708 4.4708 0 0 1-.5346-3.0137l.142.0852 4.783 2.7582a.7712.7712 0 0 0 .7806 0l5.8428-3.3685v2.3324a.0804.0804 0 0 1-.0332.0615L9.74 19.9502a4.4992 4.4992 0 0 1-6.1408-1.6464zM2.3408 7.8956a4.485 4.485 0 0 1 2.3655-1.9728V11.6a.7664.7664 0 0 0 .3879.6765l5.8144 3.3543-2.0201 1.1685a.0757.0757 0 0 1-.071 0l-4.8303-2.7865A4.504 4.504 0 0 1 2.3408 7.872zm16.5963 3.8558L13.1038 8.364 15.1192 7.2a.0757.0757 0 0 1 .071 0l4.8303 2.7913a4.4944 4.4944 0 0 1-.6765 8.1042v-5.6772a.79.79 0 0 0-.407-.667zm2.0107-3.0231l-.142-.0852-4.7735-2.7818a.7759.7759 0 0 0-.7854 0L9.409 9.2297V6.8974a.0662.0662 0 0 1 .0284-.0615l4.8303-2.7866a4.4992 4.4992 0 0 1 6.6802 4.66zM8.3065 12.863l-2.02-1.1638a.0804.0804 0 0 1-.038-.0567V6.0742a4.4992 4.4992 0 0 1 7.3757-3.4537l-.142.0805L8.704 5.459a.7948.7948 0 0 0-.3927.6813zm1.0976-2.3654l2.602-1.4998 2.6069 1.4998v2.9994l-2.5974 1.4997-2.6067-1.4997Z",
        );
        break;
      default:
        return null;
    }

    svg.appendChild(path);
    return svg;
  }

  const copyIconShapes = {
    copy: [
      ["rect", { x: "9", y: "9", width: "13", height: "13", rx: "2" }],
      [
        "path",
        { d: "M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" },
      ],
    ],
    copied: [["path", { d: "M20 6 9 17l-5-5" }]],
    failed: [
      ["path", { d: "M18 6 6 18" }],
      ["path", { d: "M6 6l12 12" }],
    ],
  };

  function createCopyIcon(state) {
    const svgNS = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(svgNS, "svg");
    const attrs = {
      viewBox: "0 0 24 24",
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "2",
      "stroke-linecap": "round",
      "stroke-linejoin": "round",
      "aria-hidden": "true",
      focusable: "false",
    };
    for (const [name, value] of Object.entries(attrs))
      svg.setAttribute(name, value);
    for (const [tag, shapeAttrs] of copyIconShapes[state]) {
      const shape = document.createElementNS(svgNS, tag);
      for (const [name, value] of Object.entries(shapeAttrs))
        shape.setAttribute(name, value);
      svg.appendChild(shape);
    }
    return svg;
  }

  function createCopySessionButton(sessionId) {
    const button = createEl("button", "copy-session-btn");
    button.type = "button";
    const setState = (state, title, ariaLabel) => {
      if (state === "copy") delete button.dataset.state;
      else button.dataset.state = state;
      button.title = title;
      button.setAttribute("aria-label", ariaLabel);
      button.replaceChildren(createCopyIcon(state));
    };
    const reset = () =>
      setState("copy", "Copy session ID", "Copy session ID " + sessionId);
    reset();
    let resetTimer = 0;
    const showResult = (state, label) => {
      setState(state, label, label);
      clearTimeout(resetTimer);
      resetTimer = setTimeout(reset, 1500);
    };
    button.addEventListener("click", () => {
      if (!navigator.clipboard) {
        showResult("failed", "Failed to copy");
        return;
      }
      navigator.clipboard.writeText(sessionId).then(
        () => showResult("copied", "Copied"),
        () => showResult("failed", "Failed to copy"),
      );
    });
    return button;
  }

  function renderSessionList(sessions) {
    sessionListEl.replaceChildren();
    sessionCountEl.textContent =
      sessions.length + (sessions.length === 1 ? " session" : " sessions");
    if (sessions.length === 0) {
      sessionListEl.appendChild(
        createEl("div", "card empty-state", "No sessions found."),
      );
      return;
    }
    for (const session of sessions) {
      const card = createEl("article", "card session-card");
      const ribbon = createEl(
        "div",
        "session-ribbon ribbon-" + session.harness,
      );
      const badge = createEl("span", "harness-badge");
      const logo = createHarnessLogo(session.harness);
      if (logo) badge.appendChild(logo);
      badge.appendChild(createEl("span", "harness-label", session.harness));
      ribbon.appendChild(badge);
      const idGroup = createEl("span", "session-id-group");
      idGroup.appendChild(createEl("span", "session-id", session.sessionId));
      idGroup.appendChild(createCopySessionButton(session.sessionId));
      ribbon.appendChild(idGroup);
      card.appendChild(ribbon);
      let meta;
      if (session.clickable) {
        const link = createEl("a", "session-card-link session-list-meta");
        link.href = "?session=" + encodeURIComponent(session.sessionId);
        link.setAttribute(
          "aria-label",
          "Open " + session.harness + " session " + session.sessionId,
        );
        link.addEventListener("click", (event) => navigate(event, link.href));
        meta = link;
      } else {
        card.setAttribute("aria-disabled", "true");
        meta = createEl("div", "session-list-meta");
      }
      const pairs = [
        ["Directory", session.dirName || "-", session.cwd],
        ["Model", session.model || "-"],
        ["Last", formatLocalDateTime(session.lastAt)],
        ["Started", formatLocalDateTime(session.startedAt)],
        ["Prompts", "#" + session.promptCount],
      ];
      for (const [label, value, tooltip] of pairs) {
        const pair = createEl("div", "session-list-field");
        pair.appendChild(createEl("span", "meta-label", label));
        const val = createEl("span", "meta-val", value);
        if (tooltip) {
          val.title = tooltip;
          val.classList.add("session-dir-val");
        }
        pair.appendChild(val);
        meta.appendChild(pair);
      }
      card.appendChild(meta);
      sessionListEl.appendChild(card);
    }
  }

  async function refreshSessions() {
    const request = ++listRequestVersion;
    listErrorEl.classList.add("hidden");
    refreshEl.disabled = true;
    try {
      const response = await fetch("/api/sessions", { cache: "no-store" });
      if (!response.ok) throw new Error("HTTP " + response.status);
      const data = await response.json();
      if (request === listRequestVersion)
        renderSessionList(data.sessions || []);
    } catch (err) {
      if (request !== listRequestVersion) return;
      listErrorEl.textContent = "Failed to load sessions (" + err.message + ")";
      listErrorEl.classList.remove("hidden");
    } finally {
      if (request === listRequestVersion) refreshEl.disabled = false;
    }
  }

  function showCurrentView() {
    navigationVersion++;
    if (activeEventSource) activeEventSource.close();
    activeEventSource = null;
    expandedInjects.clear();
    injectBodyCache.clear();
    injectErrorMap.clear();
    injectLoadingSet.clear();
    visibleTurns = PAGE_SIZE;
    latestState = null;
    activeSession = new URLSearchParams(location.search).get("session") || null;
    listViewEl.classList.toggle("hidden", activeSession !== null);
    detailViewEl.classList.toggle("hidden", activeSession === null);
    if (activeSession === null) {
      document.title = "mem4j view";
      refreshSessions();
      return;
    }
    document.title = "mem4j view - " + activeSession;
    sessionMetaEl.textContent = "Loading session...";
    summaryBodyEl.replaceChildren();
    ratioValueEl.textContent = "-";
    ratioValueEl.classList.remove("warn", "high");
    timelineEl.replaceChildren();
    loadMoreWrapEl.classList.add("hidden");
    liveStatusEl.classList.remove("error", "connected");
    liveLabelEl.textContent = "Connecting";
    connectSSE(activeSession);
  }

  refreshEl.addEventListener("click", refreshSessions);
  backEl.addEventListener("click", (event) => navigate(event, backEl.href));
  window.addEventListener("popstate", showCurrentView);
  showCurrentView();
})();
