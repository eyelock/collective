// Global rich-text editor (ADR-0073 consistency pass). ONE convention: any
// <textarea data-rich> becomes an EasyMDE markdown editor with the same look
// everywhere. data-rich="minimal" gives a lighter toolbar (replies). Editors are
// created eagerly; CodeMirror refreshes whenever its wrapper becomes visible.
(function () {
  if (typeof EasyMDE === "undefined") return;
  var vis =
    "IntersectionObserver" in window
      ? new IntersectionObserver(function (entries) {
          entries.forEach(function (e) {
            if (e.isIntersecting && e.target._cm) e.target._cm.refresh();
          });
        })
      : null;
  function initRich(el) {
    if (!el || el.dataset.mdeInit) return;
    el.dataset.mdeInit = "1";
    var minimal = el.getAttribute("data-rich") === "minimal";
    var rows = parseInt(el.getAttribute("rows") || "0", 10);
    // EasyMDE hides the <textarea>. A hidden `required` control can't be
    // focused, so the browser SILENTLY aborts the form submit (this is what
    // killed Reply). Move required-ness off the native control and enforce it
    // ourselves at submit time below.
    var required = el.hasAttribute("required");
    if (required) {
      el.removeAttribute("required");
      el.dataset.richRequired = "1";
    }
    var opts = {
      element: el,
      autoDownloadFontAwesome: false, // self-hosted FA (solid) — see collective.css
      spellChecker: false,
      status: false,
      // Decent default height regardless of the textarea's rows (many were set
      // to 2–3, which rendered the editor near single-line). Floor it: roomy for
      // full editors (descriptions/content), modest for minimal reply boxes.
      // It still auto-grows with content, and rows>floor is respected.
      minHeight: Math.max((rows || 0) * 1.6, minimal ? 6 : 10) + "em",
      toolbar: minimal
        ? ["bold", "italic", "|", "link", "unordered-list", "|", "preview"]
        : [
            "bold",
            "italic",
            "heading",
            "|",
            "quote",
            "unordered-list",
            "ordered-list",
            "|",
            "link",
            "code",
            "|",
            "preview",
            "guide",
          ],
    };
    // Opt-in line numbers (data-line-numbers): long-form bodies want a gutter,
    // and the authoring guidance (e.g. the 500-line nudge) is line-based. EasyMDE
    // forwards lineNumbers to its underlying CodeMirror.
    if (el.hasAttribute("data-line-numbers")) opts.lineNumbers = true;
    var ed = new EasyMDE(opts);
    el._mde = ed;
    // Keep the underlying <textarea> in sync so a normal form POST (and htmx)
    // always carries the current value — never rely on EasyMDE's own timing.
    ed.codemirror.on("change", function () {
      el.value = ed.value();
    });
    el.value = ed.value();
    bindFormSubmit(el.form);
    var wrap = ed.codemirror.getWrapperElement();
    wrap._cm = ed.codemirror;
    if (vis) vis.observe(wrap);
    ed.codemirror.refresh();
    // data-scroll-end: reveal appended content (ADR-0158 capture "append" lands a
    // draft at the END of a possibly-long body). Jump the cursor + viewport there
    // so the Partner sees the new text, not the unchanged top.
    if (el.hasAttribute("data-scroll-end")) {
      setTimeout(function () {
        ed.codemirror.execCommand("goDocEnd");
        ed.codemirror.refresh();
      }, 0);
    }
  }
  // One submit handler per form: flush every rich textarea to its value, then
  // enforce our own "required" (focus the editor instead of a dead native pop).
  function bindFormSubmit(form) {
    if (!form || form.dataset.richSubmit) return;
    form.dataset.richSubmit = "1";
    form.addEventListener(
      "submit",
      function (e) {
        var firstEmpty = null;
        form.querySelectorAll("textarea[data-rich]").forEach(function (t) {
          if (t._mde) t.value = t._mde.value();
          if (t.dataset.richRequired === "1" && !t.value.trim() && !firstEmpty)
            firstEmpty = t;
        });
        if (firstEmpty) {
          e.preventDefault();
          e.stopPropagation();
          if (firstEmpty._mde) firstEmpty._mde.codemirror.focus();
        }
      },
      true,
    ); // capture: run before htmx's submit handler reads the form
  }
  function scan(root) {
    (root.querySelectorAll
      ? root.querySelectorAll("textarea[data-rich]")
      : []
    ).forEach(initRich);
  }
  document.addEventListener("DOMContentLoaded", function () {
    scan(document);
  });
  document.body.addEventListener("htmx:afterSwap", function (e) {
    scan(e.target);
  });
})();
