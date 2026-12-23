// Bridges our topbar hamburger/close-button markup to Basecoat's Sidebar
// component (basecoatui.com/components/sidebar). The component itself owns:
// open/close state on #col-sidebar, the mobile scrim (the aside IS the dimmed
// fixed overlay when open — no separate backdrop element), click-outside-to-
// close, and auto-close when a nav link/button inside it is tapped. This file
// supplies what it doesn't:
// - bridging our hamburger/close buttons to its basecoat:sidebar event API
// - Escape-to-close
// - keeping is-nav-open on <body> in sync (for the mobile scroll-lock in
//   collective.css), since the component doesn't expose that as a class hook
// - re-deriving open/closed on resize: the component computes its state ONCE
//   at init from window.innerWidth and never re-evaluates it, so shrinking a
//   desktop-open session to mobile leaves it "open" (renders as the mobile
//   overlay immediately) and widening a mobile-closed session back to desktop
//   leaves it "closed" (aside stays hidden, no sidebar at all).
(function () {
  var SIDEBAR_ID = "col-sidebar";
  var BREAKPOINT = 768;

  function dispatch(action) {
    document.dispatchEvent(
      new CustomEvent("basecoat:sidebar", {
        detail: { id: SIDEBAR_ID, action: action },
      }),
    );
  }
  window.colNavToggle = function () {
    dispatch("toggle");
  };
  window.colNavClose = function () {
    dispatch("close");
  };

  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") dispatch("close");
  });

  var aside = document.getElementById(SIDEBAR_ID);
  var toggleBtn = document.getElementById("col-navtoggle");
  if (aside) {
    var wasDesktop = window.innerWidth >= BREAKPOINT;

    var sync = function () {
      var open = aside.getAttribute("aria-hidden") !== "true";
      var mobile = window.innerWidth < BREAKPOINT;
      document.body.classList.toggle("is-nav-open", open && mobile);
      if (toggleBtn) toggleBtn.setAttribute("aria-expanded", String(open));
    };
    new MutationObserver(sync).observe(aside, {
      attributes: true,
      attributeFilter: ["aria-hidden"],
    });
    sync();

    window.addEventListener("resize", function () {
      var isDesktop = window.innerWidth >= BREAKPOINT;
      if (isDesktop === wasDesktop) return;
      wasDesktop = isDesktop;
      // Crossing the breakpoint: force the correct default for the new
      // viewport rather than stranding whatever state it was in before.
      dispatch(isDesktop ? "open" : "close");
    });
  }
})();
