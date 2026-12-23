// Theme toggle (#472): System/Light/Dark, persisted client-side only.
// base.html's inline anti-flash script reads the same 'colTheme' key before
// first paint; this file owns the menu interaction and keeps an unset
// ("system") choice following the OS live, since no storage 'change' event
// fires for that.
(function () {
  var STORAGE_KEY = "colTheme";
  var mql =
    window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)");

  function currentPref() {
    try {
      var v = localStorage.getItem(STORAGE_KEY);
      return v === "light" || v === "dark" ? v : "system";
    } catch (e) {
      return "system";
    }
  }

  function apply(pref) {
    var dark = pref === "dark" || (pref === "system" && mql && mql.matches);
    document.documentElement.classList.toggle("dark", dark);
  }

  function markActive(pref) {
    document
      .querySelectorAll("#col-thememenu-menu [data-col-theme]")
      .forEach(function (btn) {
        btn.setAttribute(
          "aria-checked",
          String(btn.getAttribute("data-col-theme") === pref),
        );
      });
  }

  function setPref(pref) {
    try {
      if (pref === "system") localStorage.removeItem(STORAGE_KEY);
      else localStorage.setItem(STORAGE_KEY, pref);
    } catch (e) {}
    apply(pref);
    markActive(pref);
  }

  markActive(currentPref());
  document
    .querySelectorAll("#col-thememenu-menu [data-col-theme]")
    .forEach(function (btn) {
      btn.addEventListener("click", function () {
        setPref(btn.getAttribute("data-col-theme"));
      });
    });

  // Live-follow the OS theme while the Partner hasn't made an explicit choice.
  if (mql) {
    var onSystemChange = function () {
      if (currentPref() === "system") apply("system");
    };
    if (mql.addEventListener) mql.addEventListener("change", onSystemChange);
    else if (mql.addListener) mql.addListener(onSystemChange);
  }
})();
