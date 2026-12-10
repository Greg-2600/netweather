// Plain language glossary tips. One shared, fixed tooltip reads from
// /static/glossary.json and attaches to explicit data-gloss markers and to a
// small whitelist of label carriers. No inline script, no third party code.
(() => {
  "use strict";

  const TIP_ID = "gloss-tip";
  const CARRIER_SELECTORS = [
    "th",
    ".atlas-section h2",
    ".atlas-section h3",
    ".atlas-stat-label",
    ".summary .chip .label",
    ".worst-state",
    ".worst-detail",
    '[data-testid="corridor-row"] td',
    ".verdict",
    ".live-pill",
    '[data-testid="target-state"]',
    ".meta dt",
    "[data-feed]",
    '[data-testid="atlas-ihi-part"] td:first-child',
    ".tor-footer > summary",
    '[data-testid="tor-budget"]',
  ].join(", ");

  let byId = new Map();
  let byMatch = new Map();
  let prefixTerms = [];
  let tip = null;
  let tipTitle = null;
  let tipText = null;
  let activeTrigger = null;
  let closeTimer = 0;
  let lastTouchAt = 0;
  let scanTimer = 0;
  let observer = null;
  const decorated = new Map();

  function normalise(value) {
    return String(value || "").replace(/\s+/g, " ").trim().toLowerCase();
  }

  // After a touch tap Chromium sends compatibility mouse events (mouseover and
  // mouseout) for the tapped label. They are not real hover: the mouseout used
  // to schedule a close, so the tip vanished about 0.2 s after a phone tap.
  // Ignore those mouse events for a short window after any touch.
  const TOUCH_MOUSE_GUARD_MS = 800;
  function recentTouch() {
    return lastTouchAt !== 0 && Date.now() - lastTouchAt < TOUCH_MOUSE_GUARD_MS;
  }
  function noteTouch() {
    lastTouchAt = Date.now();
  }

  function directChild(el, className) {
    for (const child of el.children) {
      if (child.classList.contains(className)) return child;
    }
    return null;
  }

  function isGlossChild(node) {
    return node.nodeType === Node.ELEMENT_NODE &&
      (node.classList.contains("gloss-icon") || node.classList.contains("gloss-btn"));
  }

  function leafLike(el) {
    for (const child of el.children) {
      if (!isGlossChild(child)) return false;
    }
    return true;
  }

  function labelText(el) {
    let text = "";
    for (const node of el.childNodes) {
      if (node.nodeType === Node.TEXT_NODE) {
        text += node.nodeValue;
      } else if (node.nodeType === Node.ELEMENT_NODE && !isGlossChild(node)) {
        text += node.textContent;
      }
    }
    return normalise(text);
  }

  function termFor(el, explicit) {
    if (explicit) {
      return byId.get(el.getAttribute("data-gloss") || "") || null;
    }
    const feed = el.getAttribute("data-feed");
    if (feed) {
      const known = byMatch.get(normalise(feed));
      if (known) return known;
    }
    if (!leafLike(el)) return null;
    const text = labelText(el);
    if (!text) return null;
    const exact = byMatch.get(text);
    if (exact) return exact;
    // Since #164 the Worst right now detail shows a short plain label such as
    // "Request timed out" and keeps the raw code in its title. Fall back to
    // that code so the reason still gets its glossary tip.
    if (el.classList.contains("worst-detail")) {
      const code = normalise(el.getAttribute("title") || "");
      const byCode = byMatch.get(code);
      if (byCode) return byCode;
    }
    for (const term of prefixTerms) {
      for (const prefix of term.match) {
        if (text.startsWith(prefix)) return term;
      }
    }
    return null;
  }

  function ensureIcon(el) {
    let icon = directChild(el, "gloss-icon");
    if (icon) return icon;
    icon = document.createElement("span");
    icon.className = "gloss-icon";
    icon.setAttribute("aria-hidden", "true");
    // A drawn mark keeps the label's text content unchanged, so "Down" stays
    // "Down" for existing readers and tests while the icon is visible.
    icon.innerHTML = '<svg viewBox="0 0 16 16" focusable="false" aria-hidden="true">' +
      '<circle cx="8" cy="8" r="6.6" fill="none" stroke="currentColor" stroke-width="1.2"/>' +
      '<circle cx="8" cy="4.8" r="1" fill="currentColor"/>' +
      '<rect x="7.1" y="6.9" width="1.8" height="5" rx=".9" fill="currentColor"/>' +
      '</svg>';
    el.appendChild(icon);
    return icon;
  }

  function ensureButton(el, term) {
    let button = directChild(el, "gloss-btn");
    if (!button) {
      button = document.createElement("button");
      button.type = "button";
      button.className = "gloss-btn";
      button.appendChild(ensureIcon(button));
      el.appendChild(button);
    }
    button.setAttribute("aria-label", "What does " + term.title + " mean?");
    return button;
  }

  function describe(target) {
    if (!target || !tip) return;
    target.setAttribute("aria-describedby", TIP_ID);
  }

  function cleanup(el, record) {
    el.classList.remove("gloss-term");
    delete el.dataset.glossTerm;
    for (const child of Array.from(el.children)) {
      if (isGlossChild(child)) child.remove();
    }
    const target = record.described;
    if (target && target.getAttribute("aria-describedby") === TIP_ID) {
      target.removeAttribute("aria-describedby");
    }
    decorated.delete(el);
    if (activeTrigger === el) close();
  }

  function decorate(el, term) {
    const current = decorated.get(el);
    if (current && current.term.id === term.id) return current;
    if (current) cleanup(el, current);

    el.classList.add("gloss-term");
    el.dataset.glossTerm = term.id;
    const record = { term: term, described: null };
    const link = el.closest("a");
    if (link) {
      ensureIcon(el);
      record.described = link;
      describe(link);
    } else {
      const button = ensureButton(el, term);
      record.described = button;
      describe(button);
    }
    decorated.set(el, record);
    return record;
  }

  function refresh(el, record) {
    if (!record || record.term.id !== el.dataset.glossTerm) return false;
    if (record.described && record.described.isConnected === false) return false;
    if (record.described && record.described.matches && record.described.matches("a")) {
      if (!directChild(el, "gloss-icon")) return false;
    } else {
      const button = ensureButton(el, record.term);
      record.described = button;
    }
    describe(record.described);
    return true;
  }

  function firstTrigger(link) {
    return link.querySelector(".gloss-term");
  }

  function scan() {
    if (!tip) return;
    if (observer) observer.disconnect();

    const seen = new Set();
    const explicit = document.querySelectorAll("[data-gloss]");
    for (const el of explicit) {
      const term = termFor(el, true);
      if (!term) continue;
      seen.add(el);
      decorate(el, term);
    }
    const carriers = document.querySelectorAll(CARRIER_SELECTORS);
    for (const el of carriers) {
      if (seen.has(el)) continue;
      const term = termFor(el, false);
      if (!term) continue;
      seen.add(el);
      decorate(el, term);
    }

    for (const [el, record] of Array.from(decorated)) {
      if (!seen.has(el)) {
        cleanup(el, record);
        continue;
      }
      if (!refresh(el, record)) {
        cleanup(el, record);
        const term = termFor(el, el.hasAttribute("data-gloss"));
        if (term) decorate(el, term);
      }
    }

    if (observer) {
      observer.takeRecords();
      observer.observe(document.body, {
        childList: true, subtree: true, characterData: true,
      });
    }
  }

  function scheduleScan() {
    if (scanTimer) return;
    scanTimer = window.setTimeout(() => {
      scanTimer = 0;
      scan();
    }, 40);
  }

  function place(trigger) {
    const box = trigger.getBoundingClientRect();
    const size = tip.getBoundingClientRect();
    const margin = 8;
    const gap = 6;
    let left = box.left + box.width / 2 - size.width / 2;
    left = Math.max(margin, Math.min(left, window.innerWidth - size.width - margin));
    let top = box.bottom + gap;
    if (top + size.height + margin > window.innerHeight) {
      top = box.top - size.height - gap;
    }
    if (top < margin) top = margin;
    tip.style.left = left + "px";
    tip.style.top = top + "px";
  }

  function reposition() {
    if (activeTrigger && tip && !tip.hidden) place(activeTrigger);
  }

  function openFor(trigger) {
    const term = byId.get(trigger.dataset.glossTerm || "");
    if (!term) return;
    window.clearTimeout(closeTimer);
    activeTrigger = trigger;
    tipTitle.textContent = term.title;
    tipText.textContent = term.text;
    tip.hidden = false;
    place(trigger);
  }

  function close() {
    window.clearTimeout(closeTimer);
    if (tip) tip.hidden = true;
    activeTrigger = null;
  }

  function scheduleClose(trigger) {
    if (!activeTrigger || (trigger && trigger !== activeTrigger)) return;
    window.clearTimeout(closeTimer);
    closeTimer = window.setTimeout(() => {
      if (tip && tip.matches(":hover")) return;
      close();
    }, 180);
  }

  function setup() {
    tip = document.createElement("div");
    tip.id = TIP_ID;
    tip.className = "gloss-tip";
    tip.setAttribute("role", "tooltip");
    tip.hidden = true;
    tipTitle = document.createElement("p");
    tipTitle.className = "gloss-tip-title";
    tipText = document.createElement("p");
    tipText.className = "gloss-tip-text";
    tip.append(tipTitle, tipText);
    document.body.appendChild(tip);

    tip.addEventListener("mouseenter", () => {
      if (!recentTouch()) window.clearTimeout(closeTimer);
    });
    tip.addEventListener("mouseleave", () => {
      if (!recentTouch()) scheduleClose(activeTrigger);
    });

    document.addEventListener("mouseover", (ev) => {
      if (recentTouch()) return;
      if (!(ev.target instanceof Element)) return;
      const trigger = ev.target.closest(".gloss-term");
      if (!trigger) return;
      if (ev.relatedTarget instanceof Node && trigger.contains(ev.relatedTarget)) return;
      openFor(trigger);
    });

    document.addEventListener("mouseout", (ev) => {
      if (recentTouch()) return;
      if (!(ev.target instanceof Element)) return;
      const trigger = ev.target.closest(".gloss-term");
      if (!trigger) return;
      if (ev.relatedTarget instanceof Node && trigger.contains(ev.relatedTarget)) return;
      scheduleClose(trigger);
    });

    document.addEventListener("focusin", (ev) => {
      if (!(ev.target instanceof Element)) return;
      let trigger = ev.target.closest(".gloss-term");
      if (!trigger) {
        const link = ev.target.closest("a");
        if (link) trigger = firstTrigger(link);
      }
      if (trigger) openFor(trigger);
    });

    document.addEventListener("focusout", (ev) => {
      if (!activeTrigger) return;
      if (ev.relatedTarget instanceof Node &&
          (activeTrigger.contains(ev.relatedTarget) || tip.contains(ev.relatedTarget))) {
        return;
      }
      scheduleClose(activeTrigger);
    });

    // Touch taps: on a touch screen the browser can send the compatibility
    // click to <body> instead of the tapped label (seen on the Worst right now
    // reason in #164's new grid), and Chromium's tap highlight can also make
    // that click follow the row link. Handle the tap on pointerup for touch,
    // then swallow the click that follows within a short window.
    let lastTouchTrigger = null;
    let lastTouchTapAt = 0;
    document.addEventListener("pointerdown", (ev) => {
      if (ev.pointerType === "touch") noteTouch();
    }, true);
    document.addEventListener("pointerup", (ev) => {
      if (ev.pointerType !== "touch") return;
      noteTouch();
      if (!(ev.target instanceof Element)) return;
      const button = ev.target.closest(".gloss-btn");
      const trigger = button ? button.closest(".gloss-term") : ev.target.closest(".gloss-term");
      if (!trigger) return;
      lastTouchTrigger = trigger;
      lastTouchTapAt = Date.now();
      openFor(trigger);
    }, true);

    // Browsers without pointer events still need the same guard. They are
    // passive: the tip never blocks scrolling or a tap.
    document.addEventListener("touchstart", noteTouch, { passive: true });
    document.addEventListener("touchend", noteTouch, { passive: true });

    // Capture phase, so a tap on a decorated label inside a link opens the tip
    // before the Atlas drawer script (a bubble listener on document) sees the
    // click and opens the target drawer. A tap elsewhere on the row still
    // follows the link.
    document.addEventListener("click", (ev) => {
      if (lastTouchTrigger && Date.now() - lastTouchTapAt < 1000) {
        const recent = lastTouchTrigger;
        lastTouchTrigger = null;
        ev.preventDefault();
        ev.stopImmediatePropagation();
        if (recent.isConnected) openFor(recent);
        return;
      }
      if (!(ev.target instanceof Element)) return;
      const button = ev.target.closest(".gloss-btn");
      const trigger = button ? button.closest(".gloss-term") : ev.target.closest(".gloss-term");
      if (trigger) {
        const link = trigger.closest("a[href]");
        if (link) {
          if (link.contains(ev.target)) {
            ev.preventDefault();
            ev.stopImmediatePropagation();
            openFor(trigger);
            return;
          }
        } else if (button || trigger.contains(ev.target)) {
          ev.stopPropagation();
          openFor(trigger);
          return;
        }
      }
      if (!tip.hidden && !tip.contains(ev.target) &&
          (!activeTrigger || !(activeTrigger.contains(ev.target) ||
            (activeTrigger.closest("a[href]") && activeTrigger.closest("a[href]").contains(ev.target))))) {
        close();
      }
    }, true);

    document.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape" && !tip.hidden) close();
    });

    window.addEventListener("resize", reposition);
    window.addEventListener("scroll", reposition, true);

    scan();
    if (typeof MutationObserver === "function") {
      observer = new MutationObserver(scheduleScan);
      observer.observe(document.body, {
        childList: true, subtree: true, characterData: true,
      });
    }
  }

  fetch("/static/glossary.json", { credentials: "same-origin" })
    .then((res) => {
      if (!res.ok) throw new Error("glossary unavailable");
      return res.json();
    })
    .then((data) => {
      const terms = data && Array.isArray(data.terms) ? data.terms : [];
      for (const term of terms) {
        if (!term || !term.id) continue;
        byId.set(term.id, term);
        for (const match of term.match || []) {
          const key = normalise(match);
          if (key && !byMatch.has(key)) byMatch.set(key, term);
        }
        if (term.prefix) prefixTerms.push(term);
      }
      prefixTerms.sort((a, b) => {
        const longest = (t) => (t.match || []).reduce((n, m) => Math.max(n, normalise(m).length), 0);
        return longest(b) - longest(a);
      });
      setup();
    })
    .catch(() => {
      // A missing glossary must never break the page or its other scripts.
    });
})();
