// Live board updates over SSE. Deliberately small: the server renders the grid,
// the browser only applies deltas.
(() => {
  "use strict";

  const tiles = new Map();
  const counts = new Map();
  let chips = [];

  function tileState(el) {
    // The server counts an unmeasurable target as unmeasurable even when its
    // stored state is blocked, so the live summary must use the same priority.
    if (el.dataset.measurability === "unmeasurable") return "unmeasurable";
    return el.dataset.quarantine === "true" ? "quarantined" : el.dataset.state;
  }

  function addCount(state, delta) {
    const n = (counts.get(state) || 0) + delta;
    if (n > 0) counts.set(state, n);
    else counts.delete(state);
  }

  // The board markup can be replaced when the grouping lens changes. Look the
  // nodes up again rather than keeping the ones from the first render. The
  // counts and summary chips are indexed at the same time: a live delta only
  // adjusts two counters instead of rescanning every tile and the document.
  function indexTiles() {
    tiles.clear();
    document.querySelectorAll('[data-testid="tile"]').forEach((el) => {
      tiles.set(el.dataset.target, el);
    });
    counts.clear();
    for (const el of tiles.values()) addCount(tileState(el), 1);
    chips = [];
    document.querySelectorAll("[data-count-state], [data-live-count-state]").forEach((chip) => {
      chips.push({
        el: chip,
        key: chip.dataset.countState || chip.dataset.liveCountState,
        count: chip.querySelector("b"),
        hideWhenZero: chip.hasAttribute("data-count-state") || chip.hasAttribute("data-live-count-state"),
      });
    });
  }

  function setConnection(state, text) {
    const conn = document.querySelector('[data-testid="connection"]');
    if (!conn) return;
    conn.dataset.state = state;
    conn.textContent = text;
  }

  indexTiles();

  function recount() {
    for (const chip of chips) {
      const n = counts.get(chip.key) || 0;
      if (chip.count) chip.count.textContent = String(n);
      if (chip.hideWhenZero) chip.el.hidden = n === 0;
    }
  }

  function isUp(state) {
    return state === "up" || state === "up_reachability";
  }

  function applyState(d) {
    const el = tiles.get(d.target);
    if (!el) return false;

    const wasUp = isUp(el.dataset.state);
    const before = tileState(el);
    el.dataset.state = d.state;
    el.className = "tile " + d.class;
    if (d.quarantined) el.dataset.quarantine = "true";
    else delete el.dataset.quarantine;
    const after = tileState(el);
    if (before !== after) {
      addCount(before, -1);
      addCount(after, 1);
    }

    // A tile that stops being up must never stay hidden inside a collapsed
    // group or up collection: open every enclosing details element.
    if (wasUp && !isUp(d.state)) {
      for (let p = el.parentElement; p; p = p.parentElement) {
        if (p.tagName === "DETAILS") p.open = true;
      }
    }
    // The "last seen up" timer belongs to a down target only; a live update to
    // any other state removes it rather than leaving a stale line.
    const lastUp = el.querySelector(".last-up");
    if (lastUp) lastUp.hidden = d.state !== "down";

    const glyph = el.querySelector(".glyph");
    if (glyph) glyph.textContent = d.glyph;

    // Update only the text node. Rewriting the whole .state element would
    // delete the glyph span (DESIGN.md 10.7 requires a non-colour marker) and
    // the "your connection" label.
    const stateText = el.querySelector(".state-text");
    if (stateText) stateText.textContent = d.state_text;

    el.setAttribute(
      "aria-label",
      `${d.name} (${d.target}): ${d.state_text}${d.since ? ", since " + d.since : ""}`,
    );
    return true;
  }

  if (!window.EventSource) {
    setConnection("retrying", "Live updates unsupported");
    document.addEventListener("netweather:board-updated", () => {
      indexTiles();
      setConnection("retrying", "Live updates unsupported");
    });
    return;
  }

  const es = new EventSource("/events");

  document.addEventListener("netweather:board-updated", () => {
    indexTiles();
    if (es.readyState === EventSource.OPEN) setConnection("live", "Live");
    else setConnection("retrying", "Reconnecting…");
  });

  es.onopen = () => setConnection("live", "Live");
  es.onerror = () => setConnection("retrying", "Reconnecting…");

  es.addEventListener("state", (ev) => {
    let d;
    try {
      d = JSON.parse(ev.data);
    } catch {
      return;
    }
    if (applyState(d)) recount();
  });

  // One full state per connection, sent before any delta. The page HTML was
  // rendered before the stream connected, so a change in that gap would
  // otherwise never reach the browser.
  es.addEventListener("snapshot", (ev) => {
    let d;
    try {
      d = JSON.parse(ev.data);
    } catch {
      return;
    }
    if (!d || !Array.isArray(d.targets)) return;
    for (const t of d.targets) applyState(t);
    recount();
  });

  // The incident pages are small and attribution is stored at open time, so a
  // reload is safer than patching rows and risking a stale reason.
  es.addEventListener("incident", () => {
    if (location.pathname === "/incidents" || location.pathname.startsWith("/incidents/")) {
      location.reload();
    }
  });

  // WARN and above arrive on the same stream (LOGGING.md §9). They are advisory
  // and transient, so the board keeps the newest three quietly and lets each
  // expire; the full ring is on /diagnostics.
  const logBox = document.createElement("div");
  logBox.className = "log-notice";
  logBox.dataset.testid = "log-notice";
  logBox.setAttribute("role", "status");
  logBox.setAttribute("aria-live", "polite");
  document.body.appendChild(logBox);

  es.addEventListener("log", (ev) => {
    let d;
    try {
      d = JSON.parse(ev.data);
    } catch {
      return;
    }
    const line = document.createElement("p");
    line.className = "log-line level-" + String(d.level || "").toLowerCase();
    line.dataset.testid = "log-line";
    line.textContent = `${d.time} ${d.level} ${d.message}`;
    logBox.appendChild(line);
    while (logBox.children.length > 3) logBox.firstElementChild.remove();
    setTimeout(() => line.remove(), 20000);
  });
})();
