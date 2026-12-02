// Ticks "how long ago" text in place. The server renders each <time class="age">
// with the age in milliseconds as of render time (data-age-ms) and the text for
// that moment, so the page is right without this script. The script only adds
// the time the element has been on this page, measured on the client's own
// clock as a difference, so a skewed client clock never changes the answer and
// no request is made. The text is not in a live region: a screen reader reads it
// when it reaches it and is not interrupted by every tick.
(() => {
  "use strict";

  // Keep these rules identical to formatAge in internal/web/age.go.
  function format(ms) {
    const minutes = Math.floor(Math.max(0, ms) / 60000);
    if (minutes < 1) return "under 1m";
    if (minutes < 60) return minutes + "m";
    if (minutes < 24 * 60) return Math.floor(minutes / 60) + "h " + (minutes % 60) + "m";
    return Math.floor(minutes / (24 * 60)) + "d " + Math.floor((minutes % (24 * 60)) / 60) + "h";
  }

  function tick() {
    const now = Date.now();
    document.querySelectorAll("time.age[data-age-ms]").forEach((el) => {
      const base = Number(el.dataset.ageMs);
      if (!Number.isFinite(base)) return;
      if (el.dataset.seenAt === undefined) el.dataset.seenAt = String(now);
      const text = format(base + (now - Number(el.dataset.seenAt)));
      if (el.textContent !== text) el.textContent = text;
    });
  }

  tick();
  setInterval(tick, 1000);
})();
