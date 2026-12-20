// Atlas pin interaction. Every detail string is rendered by the server into
// data-* attributes, so this file only copies text into one panel: no fetches,
// no DOM construction for each marker, and no inline script. Hover and focus
// are handled by CSS; click (or Enter/Space on a focusable corridor line) pins.
(() => {
  "use strict";

  const panel = document.querySelector('[data-testid="atlas-pin"]');
  if (!panel) return;

  const title = panel.querySelector('[data-testid="atlas-pin-title"]');
  const detail = panel.querySelector('[data-testid="atlas-pin-detail"]');
  const unpin = panel.querySelector('[data-testid="atlas-unpin"]');
  if (!title || !detail || !unpin) return;

  const defaultTitle = title.textContent;
  const defaultDetail = detail.textContent;

  function clear() {
    panel.dataset.pinned = "false";
    delete panel.dataset.pinnedTitle;
    title.textContent = defaultTitle;
    detail.textContent = defaultDetail;
    unpin.hidden = true;
  }

  function pin(source) {
    const d = source.dataset;
    const label = d.atlasKind || "Marker";
    const name = d.atlasTitle || "unknown";
    title.textContent = label + " · " + name;
    detail.textContent = d.atlasDetail || defaultDetail;
    panel.dataset.pinned = "true";
    panel.dataset.pinnedTitle = name;
    unpin.hidden = false;
  }

  function sourceAt(target) {
    return target instanceof Element ? target.closest("[data-atlas-kind]") : null;
  }

  document.addEventListener("click", (ev) => {
    const source = sourceAt(ev.target);
    if (!source) return;
    if (!panel.contains(source)) ev.preventDefault();
    pin(source);
  });

  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "Enter" && ev.key !== " ") return;
    const source = sourceAt(ev.target);
    if (!source || !source.matches("svg g")) return;
    ev.preventDefault();
    pin(source);
  });

  unpin.addEventListener("click", () => clear());
})();

// In-page detail panels. Detail HTML is fetched from the existing same-origin
// routes and injected as inert markup; scripts and remote references are never
// executed from the fetched document.
(() => {
  "use strict";

  const dialog = document.querySelector('[data-testid="atlas-detail"]');
  const body = dialog && dialog.querySelector('[data-testid="atlas-detail-body"]');
  const close = dialog && dialog.querySelector('[data-testid="atlas-detail-close"]');
  if (!dialog || !body || !close) return;

  const hide = () => {
    if (typeof dialog.close === "function") dialog.close();
    else dialog.removeAttribute("open");
  };
  close.addEventListener("click", hide);
  dialog.addEventListener("click", (ev) => {
    if (ev.target === dialog) hide();
  });

  document.addEventListener("click", async (ev) => {
    const link = ev.target instanceof Element
      ? ev.target.closest('a[href^="/targets/"], a[href^="/incidents/"]')
      : null;
    if (!link || ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey) return;
    const url = new URL(link.getAttribute("href"), location.origin);
    if (url.origin !== location.origin) return;
    ev.preventDefault();
    try {
      const res = await fetch(url.pathname + url.search, { credentials: "same-origin" });
      if (!res.ok) {
        location.assign(url.pathname + url.search);
        return;
      }
      const doc = new DOMParser().parseFromString(await res.text(), "text/html");
      const main = doc.querySelector("main");
      const nodes = main
        ? Array.from(main.childNodes).map((n) => document.importNode(n, true))
        : [document.createTextNode("No detail is available for this item.")];
      body.replaceChildren(...nodes);
      if (typeof dialog.showModal === "function") dialog.showModal();
      else dialog.setAttribute("open", "");
    } catch (err) {
      location.assign(url.pathname + url.search);
    }
  });
})();

// Incident times arrive as UTC text. Show them in the viewer's own local time;
// the server-rendered UTC value remains the no-JS fallback and the title.
(() => {
  "use strict";

  for (const el of document.querySelectorAll(".js-local-time[data-utc]")) {
    const raw = el.dataset.utc || "";
    const date = new Date(raw.replace(" ", "T") + "Z");
    if (Number.isNaN(date.getTime())) continue;
    el.title = raw + " UTC";
    el.textContent = date.toLocaleString();
  }
})();

// Corridor rows carry the server's 24-point RTT shape and baseline markers.
// Each row gets a compact inline SVG polyline, so the page does not repeat one
// large chart per route. No extra fetch, no inline script, no page reload.
(() => {
  "use strict";

  const heights = { "▁": 12.5, "▂": 25, "▃": 37.5, "▄": 50,
    "▅": 62.5, "▆": 75, "▇": 87.5, "█": 100 };

  for (const spark of document.querySelectorAll("svg.corridor-spark[data-spark]")) {
    const chars = Array.from(spark.dataset.spark || "");
    if (!chars.length) continue;
    const line = spark.querySelector("polyline");
    if (!line) continue;

    const width = 120;
    const height = 24;
    const pad = 1;
    const points = chars.map((ch, i) => {
      const x = chars.length === 1 ? width / 2 : pad + (i / (chars.length - 1)) * (width - pad * 2);
      const y = height - pad - ((heights[ch] || 0) / 100) * (height - pad * 2);
      return x.toFixed(1) + "," + y.toFixed(1);
    });
    line.setAttribute("points", points.join(" "));
    spark.dataset.rendered = "true";
  }

  const pill = document.querySelector('[data-testid="atlas-live"]');
  let connObserver = null;
  // The connection line lives in the target board, which a group change
  // replaces. Re-bind so the live pill keeps following the line on the page.
  function bindConnectionMirror() {
    const conn = document.querySelector('[data-testid="connection"]');
    if (!conn || !pill || typeof MutationObserver !== "function") return;
    const sync = () => {
      const state = conn.dataset.state || "connecting";
      const verdict = (pill.dataset.verdict || "").trim();
      let label;
      let cls;
      if (state === "live") {
        cls = verdict ? verdict.toLowerCase() : "live";
        label = verdict ? "LIVE · " + verdict : "LIVE";
      } else if (state === "retrying") {
        cls = "retrying";
        label = "RECONNECTING";
      } else {
        cls = "connecting";
        label = "CONNECTING";
      }
      pill.dataset.state = cls;
      if (pill.textContent !== label) pill.textContent = label;
    };
    if (connObserver) connObserver.disconnect();
    connObserver = new MutationObserver(sync);
    connObserver.observe(conn, {
      attributes: true, childList: true, characterData: true, subtree: true,
    });
    sync();
  }
  bindConnectionMirror();
  document.addEventListener("netweather:board-updated", bindConnectionMirror);
})();

// Coverage history arrives as one point per day. Render it as a small inline
// SVG line with a few date labels. The server-rendered list stays as the no-JS
// fallback and is replaced once the chart is ready.
(() => {
  "use strict";

  function renderTrend(chart) {
    const svg = chart.querySelector("[data-trend-chart]");
    const line = svg && svg.querySelector(".trend-line");
    const labels = svg && svg.querySelector(".trend-labels");
    const items = Array.from(chart.querySelectorAll(".trend-values li"));
    if (!svg || !line || !items.length) return;

    const values = items.map((li) => Number.parseFloat(li.dataset.coverage) || 0);
    const min = Math.min(...values);
    const max = Math.max(...values);
    const span = max - min || 1;
    const width = 320;
    const height = 90;
    const padX = 10;
    const padTop = 10;
    const padBottom = 22;
    const n = values.length;
    const points = values.map((value, i) => {
      const x = n === 1 ? width / 2 : padX + (i / (n - 1)) * (width - padX * 2);
      const y = height - padBottom - ((value - min) / span) * (height - padTop - padBottom);
      return [x, y];
    });

    line.setAttribute("points", points.map((p) => p[0].toFixed(1) + "," + p[1].toFixed(1)).join(" "));

    if (labels) {
      labels.replaceChildren();
      const indexes = Array.from(new Set([0, Math.floor((n - 1) / 2), n - 1]))
        .filter((i) => i >= 0 && i < n);
      for (const i of indexes) {
        const text = document.createElementNS("http://www.w3.org/2000/svg", "text");
        text.setAttribute("x", points[i][0].toFixed(1));
        text.setAttribute("y", String(height - 6));
        text.setAttribute("text-anchor", i === 0 ? "start" : (i === n - 1 ? "end" : "middle"));
        text.textContent = (items[i].dataset.day || "").slice(5);
        labels.appendChild(text);
      }
    }
    chart.classList.add("trend-ready");
  }

  for (const chart of document.querySelectorAll('[data-testid="atlas-trend"]')) {
    renderTrend(chart);
  }
})();

// The healthy US hubs are one disclosure so a phone can fold them below the
// problem cities. On a wide screen the same cards move back into the outer
// auto-fill grid, preserving the flat treemap desktop had before. Only the
// disclosure and card placement change; no hub data is fetched or rebuilt.
(() => {
  "use strict";

  const healthy = document.querySelector('[data-testid="atlas-hub-healthy"]');
  if (!healthy || typeof window.matchMedia !== "function") return;
  const outer = healthy.closest(".hub-grid");
  const grid = healthy.querySelector(".hub-grid-healthy");
  if (!outer || !grid) return;

  const cards = Array.from(grid.querySelectorAll('[data-testid="atlas-hub"]'));
  const phone = window.matchMedia("(max-width: 600px)");
  const sync = () => {
    if (phone.matches) {
      healthy.hidden = false;
      for (const card of cards) grid.appendChild(card);
      healthy.open = false;
    } else {
      for (const card of cards) outer.appendChild(card);
      healthy.open = true;
      healthy.hidden = true;
    }
  };
  if (typeof phone.addEventListener === "function") {
    phone.addEventListener("change", sync);
  } else if (typeof phone.addListener === "function") {
    phone.addListener(sync);
  }
  sync();
})();

// Group lenses swap the board in place. Following the link would reload the
// atlas and drop scroll position and keyboard focus. The chosen group stays in
// the query string, so the address bar is updated with replaceState. A modified
// click (new tab, for example) is left to the browser. Without this script the
// same links are ordinary hrefs.
(() => {
  "use strict";

  const groupLinkSelector = "a[data-group], a[data-atlas-group]";

  function groupAttr(link) {
    return link.hasAttribute("data-group") ? "data-group" : "data-atlas-group";
  }

  function cssValue(value) {
    return String(value).replace(/\\/g, "\\\\").replace(/"/g, '\\"');
  }

  function sameOriginPath(href) {
    let url;
    try {
      url = new URL(href, location.origin);
    } catch {
      return "";
    }
    if (url.origin !== location.origin) return "";
    if (!url.pathname.startsWith("/") || url.pathname.startsWith("//")) return "";
    return url.pathname + url.search;
  }

  function swap(doc, selector) {
    const next = doc.querySelector(selector);
    const cur = document.querySelector(selector);
    if (!next || !cur) return false;
    cur.replaceWith(document.importNode(next, true));
    return true;
  }

  function restoreControl(selector, viewportTop, scrollX, scrollY) {
    const el = document.querySelector(selector);
    if (!(el instanceof HTMLElement)) {
      window.scrollTo(scrollX, scrollY);
      return;
    }
    const delta = el.getBoundingClientRect().top - viewportTop;
    if (Math.abs(delta) > 0.5) window.scrollTo(scrollX, window.scrollY + delta);
    try {
      el.focus({ preventScroll: true, focusVisible: true });
    } catch {
      el.focus();
    }
  }

  let generation = 0;

  document.addEventListener("click", (ev) => {
    const link = ev.target instanceof Element ? ev.target.closest(groupLinkSelector) : null;
    if (!link) return;
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    const nextURL = sameOriginPath(link.getAttribute("href") || "");
    if (!nextURL) return;
    ev.preventDefault();
    if (link.getAttribute("aria-current") === "true") return;

    const scrollX = window.scrollX;
    const scrollY = window.scrollY;
    const viewportTop = link.getBoundingClientRect().top;
    const attr = groupAttr(link);
    const key = link.getAttribute(attr) || "";
    const nav = link.closest("nav");
    const navID = nav ? (nav.getAttribute("data-testid") || "") : "";
    const focusSelector = navID
      ? '[data-testid="' + cssValue(navID) + '"] [' + attr + '="' + cssValue(key) + '"]'
      : '[' + attr + '="' + cssValue(key) + '"]';
    const token = ++generation;

    void (async () => {
      try {
        const res = await fetch(nextURL, {
          credentials: "same-origin",
          cache: "no-store",
          headers: { Accept: "text/html" },
        });
        if (token !== generation) return;
        if (!res.ok) {
          location.assign(nextURL);
          return;
        }
        const doc = new DOMParser().parseFromString(await res.text(), "text/html");
        if (token !== generation) return;
        if (!doc.querySelector('[data-testid="atlas"]')
            || !swap(doc, '[data-testid="atlas-board"]')
            || !swap(doc, '[data-testid="atlas-targets"]')) {
          location.assign(nextURL);
          return;
        }
        history.replaceState(null, "", nextURL);
        restoreControl(focusSelector, viewportTop, scrollX, scrollY);
        document.dispatchEvent(new CustomEvent("netweather:board-updated"));
        requestAnimationFrame(() => {
          if (token !== generation) return;
          restoreControl(focusSelector, viewportTop, scrollX, scrollY);
        });
      } catch {
        if (token !== generation) return;
        location.assign(nextURL);
      }
    })();
  });
})();
