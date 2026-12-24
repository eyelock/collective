// Flash → Basecoat toast bridge (ADR-0124).
//
// injectFlashes (services/web/main.go) collects each page's transient messages
// into hidden #col-flashes carriers in base.html. Here we turn each carrier into
// a Basecoat toast by dispatching `basecoat:toast`, which Basecoat's toaster
// renders (icon, timer, dismiss) into the #toaster region.
//
// Timing: basecoat-all.min.js is deferred, and its toaster only captures the
// container element during init — dispatching before that logs "toaster not
// found". So we fire on `basecoat:initialized`, with a `load` fallback in case
// init already ran before this script attached. A once-guard keeps it single.
(function () {
  "use strict";
  var done = false;

  // Basecoat's toaster builds HTML from the description; a message is text.
  function asText(s) {
    var el = document.createElement("div");
    el.textContent = s;
    return el.innerHTML;
  }

  function popFlashes() {
    if (done) return;
    var box = document.getElementById("col-flashes");
    if (!box) return;
    if (!document.querySelector(".toaster")) return; // toaster not in DOM yet
    done = true;

    box.querySelectorAll(".col-flash").forEach(function (el) {
      var cfg = {
        category: el.dataset.category || "info",
        description: asText(el.dataset.description || ""),
      };
      // data-duration=-1 means "no auto-dismiss" (errors require a click).
      if (el.dataset.duration) cfg.duration = parseInt(el.dataset.duration, 10);
      document.dispatchEvent(
        new CustomEvent("basecoat:toast", { detail: { config: cfg } }),
      );
    });
    box.remove();
  }

  document.addEventListener("basecoat:initialized", popFlashes);
  window.addEventListener("load", popFlashes);
})();
