// Keeps a sidebar link's aria-current — and, where present, a page's own
// title — in sync with whichever of several same-page anchors is actually
// showing right now. Needed for a sidebar entry that points into one
// specific tab of a grouped/tabbed page — e.g. the "Collective admin"
// section's People/Agents/Governance/Comms links, each pointing at one
// representative tab of its own 2-3 tab group on /admin. .Section alone
// can't drive either of these there (all four routes render the same
// page/Section — only the URL fragment tells them apart), so this reads the
// live DOM instead: [data-sync-panel] names the tabpanel id whose
// hidden/shown state decides whether a sidebar link should look active;
// [data-group-label] names the same kind of panel's human label, mirrored
// into any element with id="admin-group-label" so the page's own <h1> can
// say which group is showing. Generic — any future grouped-sidebar page can
// reuse either by adding the attribute, no per-page wiring.
(function () {
  function panelVisible(id) {
    var panel = document.getElementById(id);
    if (!panel) return false;
    while (panel) {
      if (panel.hasAttribute("hidden")) return false;
      var parent = panel.parentElement;
      panel = parent ? parent.closest('[role="tabpanel"]') : null;
    }
    return true;
  }
  function sync() {
    document.querySelectorAll("[data-sync-panel]").forEach(function (a) {
      if (panelVisible(a.getAttribute("data-sync-panel"))) {
        a.setAttribute("aria-current", "page");
      } else {
        a.removeAttribute("aria-current");
      }
    });
    var labelTarget = document.getElementById("admin-group-label");
    if (labelTarget) {
      var current = "";
      document.querySelectorAll("[data-group-label]").forEach(function (p) {
        if (!p.hasAttribute("hidden"))
          current = p.getAttribute("data-group-label");
      });
      labelTarget.textContent = current ? " — " + current : "";
    }
  }
  // Registered after tabs-hash.js's own script tag, so on the shared
  // DOMContentLoaded/basecoat:initialized/hashchange triggers this always
  // observes hidden-attribute state AFTER tabs-hash.js has finished updating
  // it for the current hash, never a stale pre-sync snapshot.
  document.addEventListener("DOMContentLoaded", function () {
    setTimeout(sync, 0);
  });
  document.addEventListener("basecoat:initialized", sync, true);
  window.addEventListener("hashchange", sync);
})();
