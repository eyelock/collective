// Styled tooltip (#385) — replaces native title= with a themed, Basecoat-aligned
// bubble. Any element with data-tooltip="label" gets: hover (after a short,
// intentional delay) and keyboard-focus (immediate) triggers, role="tooltip" +
// aria-describedby wiring, and fixed-position placement that flips below the
// trigger when it would clip off the top of the viewport (drawers/panels).
//
// One shared bubble node, repositioned per trigger, rather than a node per
// data-tooltip element — cheaper and matches the app's delegated-listener idiom
// (concierge.js, form-controls.js) so it keeps working after htmx swaps without
// re-binding.
(function () {
  var TIP_ID = "col-tooltip";
  var SHOW_DELAY = 400; // ms; intentional vs. the native ~1s, not a copy of it
  var showTimer = null;
  var current = null;

  function bubble() {
    var el = document.getElementById(TIP_ID);
    if (!el) {
      el = document.createElement("div");
      el.id = TIP_ID;
      el.className = "col-tooltip";
      el.setAttribute("role", "tooltip");
      document.body.appendChild(el);
    }
    return el;
  }

  function place(target, tip) {
    var r = target.getBoundingClientRect();
    tip.style.top = "-9999px";
    tip.style.left = "-9999px";
    tip.classList.add("is-visible");
    var tr = tip.getBoundingClientRect();
    var top = r.top - tr.height - 8;
    var left = r.left + r.width / 2 - tr.width / 2;
    if (top < 4) top = r.bottom + 8; // flip below when it would clip at the top
    if (left < 4) left = 4;
    var maxLeft = window.innerWidth - tr.width - 4;
    if (left > maxLeft) left = maxLeft;
    tip.style.top = top + "px";
    tip.style.left = left + "px";
  }

  function show(target) {
    var text = target.getAttribute("data-tooltip");
    if (!text) return;
    var tip = bubble();
    tip.textContent = text;
    target.setAttribute("aria-describedby", TIP_ID);
    current = target;
    place(target, tip);
  }

  function hide(target) {
    if (target && target !== current) return;
    clearTimeout(showTimer);
    var tip = document.getElementById(TIP_ID);
    if (tip) tip.classList.remove("is-visible");
    if (current) current.removeAttribute("aria-describedby");
    current = null;
  }

  function schedule(target) {
    if (target === current) return;
    clearTimeout(showTimer);
    showTimer = setTimeout(function () {
      show(target);
    }, SHOW_DELAY);
  }

  document.addEventListener("mouseover", function (e) {
    var t = e.target.closest && e.target.closest("[data-tooltip]");
    if (t) schedule(t);
  });
  document.addEventListener("mouseout", function (e) {
    var t = e.target.closest && e.target.closest("[data-tooltip]");
    if (t) hide(t);
  });
  document.addEventListener("focusin", function (e) {
    var t = e.target.closest && e.target.closest("[data-tooltip]");
    if (t) {
      clearTimeout(showTimer);
      show(t); // keyboard focus: no delay
    }
  });
  document.addEventListener("focusout", function (e) {
    var t = e.target.closest && e.target.closest("[data-tooltip]");
    if (t) hide(t);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") hide(current);
  });

  // Dismiss on any htmx swap or scroll. The shared bubble is only hidden on the
  // trigger's mouseout/focusout — but a trigger can be REMOVED or MOVED from
  // under a visible tooltip (htmx OOB swaps, the notification-bell poll, thread
  // refreshes, drawer scroll), and those events never fire on a detached node,
  // leaving the bubble stuck at its last position. Force-hide on those signals.
  function forceHide() {
    clearTimeout(showTimer);
    var tip = document.getElementById(TIP_ID);
    if (tip) tip.classList.remove("is-visible");
    if (current) current.removeAttribute("aria-describedby");
    current = null;
  }
  [
    "htmx:beforeSwap",
    "htmx:beforeCleanupElement",
    "htmx:historyRestore",
  ].forEach(function (evt) {
    document.body.addEventListener(evt, forceHide);
  });
  // Capture-phase so a scroll inside any panel (the drawer thread) dismisses too.
  window.addEventListener("scroll", forceHide, true);
})();
