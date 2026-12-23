// Hash deep-linking for Basecoat tabs. Basecoat's own tab JS switches panels on
// click but has no URL awareness; this keeps our /page#panel-id deep links (and
// the legacy ?tab=name query) working, and writes the hash back when a tab is
// activated — across every Basecoat `.tabs` group on the page. Generic: it keys
// off [role=tab][aria-controls], so no per-page wiring.
//
// A `.tabs` group marked `data-no-hash` (e.g. a nested sub-tab widget) is ignored
// here: Basecoat still switches its panels, but it never touches the URL hash, so
// it can't fight the page's primary tab set for the hash. Some pages invert this:
// an outer "group switcher" wraps several independently deep-linkable inner tab
// sets (e.g. /admin's People/Agents/Governance/Comms groups, each with its own
// 2-3 tabs) — there, `data-no-hash` goes on the OUTER nav instead, since the hash
// should reflect the specific inner tab, not which group contains it.
(function () {
  function esc(s) {
    return window.CSS && CSS.escape ? CSS.escape(s) : s;
  }
  function hashable(tab) {
    return tab && !tab.closest("[data-no-hash]");
  }
  function tabForId(id) {
    if (!id) return null;
    var tabs = document.querySelectorAll(
      '[role="tab"][aria-controls="' + esc(id) + '"]',
    );
    for (var i = 0; i < tabs.length; i++) if (hashable(tabs[i])) return tabs[i];
    return null;
  }
  // Same lookup, but ignoring data-no-hash — used only to find and click a
  // wrapping group tab so its (possibly non-hashable) panel actually opens.
  function anyTabForId(id) {
    if (!id) return null;
    var tabs = document.querySelectorAll(
      '[role="tab"][aria-controls="' + esc(id) + '"]',
    );
    return tabs.length ? tabs[0] : null;
  }
  // A tab is "visible" only if every tabpanel wrapping it (however many levels
  // of nested .tabs groups deep) is currently un-hidden — not just aria-selected,
  // which each independent .tabs instance tracks on its own regardless of
  // whether an ancestor group is the one actually showing right now.
  function visible(tab) {
    var panel = document.getElementById(tab.getAttribute("aria-controls"));
    while (panel) {
      if (panel.hasAttribute("hidden")) return false;
      var parent = panel.parentElement;
      panel = parent ? parent.closest('[role="tabpanel"]') : null;
    }
    return true;
  }
  function activeTabId() {
    var sels = document.querySelectorAll('[role="tab"][aria-selected="true"]');
    for (var i = 0; i < sels.length; i++)
      if (hashable(sels[i]) && visible(sels[i]))
        return sels[i].getAttribute("aria-controls");
    return "";
  }
  // The chain of tabs from the deep-linked panel up through every wrapping
  // group tab (deepest first) — clicking all of them, not just the innermost,
  // is what actually makes a nested deep link (e.g. #analytics inside the
  // Governance group) visible rather than stuck behind a hidden ancestor panel.
  function ancestorChain(id) {
    var chain = [];
    var panel = document.getElementById(id);
    while (panel) {
      var tab = anyTabForId(panel.id);
      if (!tab) break;
      chain.push(tab);
      var parent = panel.parentElement;
      panel = parent ? parent.closest('[role="tabpanel"]') : null;
    }
    return chain;
  }
  // Point the URL at the active tab, dropping one-shot params (flash, tab) so
  // they don't linger or re-fire a flash on refresh. Any other query params are
  // kept. replaceState → no history spam, no hashchange loop.
  function writeHash(id) {
    var params = new URLSearchParams(location.search);
    params.delete("flash");
    params.delete("tab");
    var q = params.toString();
    history.replaceState(
      null,
      "",
      location.pathname + (q ? "?" + q : "") + (id ? "#" + id : ""),
    );
  }
  // Activate the tab named by ?tab=, #hash, or the stashed initial hash (see
  // base.html's head script — it strips the real #hash before the browser can
  // act on it, to dodge a late scroll-to-fragment retry once this un-hides the
  // panel; consumed here once, then cleared so a later hashchange isn't fooled
  // by a stale value).
  function syncFromLocation() {
    var params = new URLSearchParams(location.search);
    var id =
      params.get("tab") ||
      location.hash.slice(1) ||
      window.__colInitialHash ||
      "";
    var wasStashed = !!window.__colInitialHash;
    window.__colInitialHash = null;
    var tab = tabForId(id);
    if (tab) {
      ancestorChain(id).forEach(function (t) {
        if (t.getAttribute("aria-selected") !== "true") t.click(); // drives Basecoat's own panel switch, at every nesting level
      });
    }
    // Clean up post-redirect one-shot params (e.g. ?flash=Saved.&tab=details)
    // and restore the hash the head script stripped.
    if (params.has("flash") || params.has("tab") || id)
      writeHash(id || activeTabId());
    // Belt-and-braces: even with the hash stripped up front (base.html head
    // script), re-adding it here via writeHash above can still make the
    // browser scroll to the now-visible panel — empirically, not right away,
    // but on a delayed pass some time after `load` (this doesn't match a single
    // clean hook, so a few corrective passes over the following second beat it
    // reliably rather than chasing the exact browser-internal trigger).
    if (wasStashed && id) {
      [0, 50, 150, 400, 900].forEach(function (ms) {
        setTimeout(function () {
          window.scrollTo(0, 0);
        }, ms);
      });
    }
  }
  // Mirror the active tab into the URL on tab change (also clears flash/tab).
  // Delegated so it survives htmx swaps. Sub-tabs (data-no-hash) are skipped —
  // except a click on one still reflects whichever hashable tab is now visible
  // underneath it (e.g. clicking the Agents group tab writes "#agents", the
  // group's own default inner tab), once Basecoat's own click handling settles.
  document.addEventListener("click", function (e) {
    var tab = e.target.closest
      ? e.target.closest('[role="tab"][aria-controls]')
      : null;
    if (!tab) return;
    if (hashable(tab)) {
      writeHash(tab.getAttribute("aria-controls"));
      return;
    }
    setTimeout(function () {
      writeHash(activeTabId());
    }, 0);
  });
  // Basecoat inits its components around DOMContentLoaded; sync just after, and
  // again on the (non-bubbling) basecoat:initialized via capture, plus on manual
  // hash changes (e.g. a deep link clicked while already on the page).
  document.addEventListener("DOMContentLoaded", function () {
    setTimeout(syncFromLocation, 0);
  });
  document.addEventListener("basecoat:initialized", syncFromLocation, true);
  window.addEventListener("hashchange", syncFromLocation);
})();
