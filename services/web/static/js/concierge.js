// Called from the concierge form's onsubmit attribute. Fires on the native submit
// event, which is reliable regardless of htmx swap ancestry. Reads the
// textarea value (htmx captures it during the same event), appends the
// optimistic "you" bubble to the thread, then defers the textarea clear so
// htmx has already serialised the value before we wipe it.
function conciergeOnSubmit(form) {
  var ta = form.querySelector("[name=question]");
  var q = ((ta && ta.value) || "").trim();
  var fileInput = form.querySelector('input[type="file"]');
  var hasFile = fileInput && fileInput.files && fileInput.files.length > 0;
  if (q || hasFile) {
    var thread = document.getElementById("col-concierge-thread");
    if (thread) {
      var wrap = document.createElement("div");
      wrap.className = "col-concierge-turn col-concierge-you";
      // Mirror the server-rendered turn so a transcript export taken before the
      // htmx swap still captures this just-sent turn (see concierge_turns).
      wrap.setAttribute("data-role", "you");
      wrap.setAttribute("data-md", q);
      wrap.setAttribute("data-time", new Date().toISOString());
      var roleLabel = document.createElement("span");
      roleLabel.className = "col-concierge-role";
      roleLabel.textContent = "You";
      wrap.appendChild(roleLabel);
      if (hasFile) {
        var img = document.createElement("img");
        img.className = "col-concierge-thumb";
        img.alt = fileInput.files[0].name;
        wrap.appendChild(img);
        conciergeShowPreview(img, fileInput.files[0]);
      }
      if (q) {
        var p = document.createElement("p");
        p.textContent = q;
        wrap.appendChild(p);
      }
      thread.appendChild(wrap);
      thread.scrollTop = thread.scrollHeight;
    }
  }
  // Defer clear: htmx serialises the form synchronously inside its own submit
  // listener; setTimeout(0) fires in the next task, after that's done.
  setTimeout(function () {
    if (ta) ta.value = "";
    if (fileInput) {
      fileInput.value = "";
      var fname = form.querySelector(".col-concierge-filename");
      if (fname) fname.textContent = "";
    }
  }, 0);
}
// Reads the attached file into the preview. The File is held by the reader, so
// clearing the form afterwards does not affect it.
function conciergeShowPreview(img, file) {
  var reader = new FileReader();
  reader.onload = function () {
    img.src = reader.result;
  };
  reader.readAsDataURL(file);
}
// Pin the thread to the latest turn. requestAnimationFrame waits for layout
// of the new content; the timeout re-pins after the drawer's 0.18s width
// transition reflows the turns.
function conciergeScrollToLatest() {
  var thread = document.getElementById("col-concierge-thread");
  if (!thread) return;
  function pin() {
    thread.scrollTop = thread.scrollHeight;
  }
  requestAnimationFrame(pin);
  setTimeout(pin, 220);
}
// Body-level because htmx fires afterSwap on the swap target (the thread or
// the whole drawer), never on the form that made the request.
document.addEventListener("htmx:afterSwap", function (e) {
  var t = e.target;
  if (!t) return;
  if (
    t.id === "col-concierge-thread" ||
    (t.querySelector && t.querySelector("#col-concierge-thread"))
  ) {
    conciergeScrollToLatest();
  }
});
// Prevent drag-and-drop from inserting a local file path as text. Route the
// dropped file to the file input instead so it's included in the next submission.
//
// Delegated: a drawer redraw replaces the form, so bind once on document.
(function () {
  // A drag event's target can be a text node, which has no closest().
  function formAt(node) {
    var el = node && node.nodeType === 1 ? node : node && node.parentElement;
    return el && el.closest(".col-concierge-form");
  }
  document.addEventListener("dragover", function (e) {
    if (formAt(e.target)) e.preventDefault();
  });
  document.addEventListener("drop", function (e) {
    var form = formAt(e.target);
    if (!form) return;
    e.preventDefault();
    var files = e.dataTransfer && e.dataTransfer.files;
    if (!files || !files.length) return;
    var fileInput = form.querySelector('input[type="file"]');
    if (fileInput) {
      var dt = new DataTransfer();
      dt.items.add(files[0]);
      fileInput.files = dt.files;
      // Bubbles, as a real change does, so the listener below hears it.
      fileInput.dispatchEvent(new Event("change", { bubbles: true }));
    }
  });
})();
// Show the selected filename next to the Attach button when the file input changes.
(function () {
  document.addEventListener("change", function (e) {
    var fileInput = e.target;
    if (!fileInput.matches('.col-concierge-form input[type="file"]')) return;
    var label = fileInput
      .closest(".col-concierge-form")
      .querySelector(".col-concierge-filename");
    if (!label) return;
    label.textContent =
      fileInput.files && fileInput.files.length > 0
        ? fileInput.files[0].name
        : "";
  });
})();

// Concierge maximize toggle. The drawer is re-rendered by htmx on every
// toggle/ask/target swap, so the maximized state lives in localStorage and is
// re-applied after each swap rather than held on the (replaced) element.
(function () {
  var KEY = "collectiveConciergeMax";
  function apply() {
    var aside = document.getElementById("col-concierge");
    if (!aside) return;
    // Default to maximized on first use; restoring down persists '0'.
    var stored = localStorage.getItem(KEY);
    var max = stored === null ? true : stored === "1";
    aside.classList.toggle("is-max", max);
    var icon = aside.querySelector(".col-concierge-max i");
    if (icon) icon.className = max ? "fas fa-compress" : "fas fa-expand";
    var btn = aside.querySelector(".col-concierge-max");
    if (btn) {
      btn.setAttribute("aria-label", max ? "Restore" : "Maximize");
      btn.setAttribute("data-tooltip", max ? "Restore" : "Maximize");
    }
  }
  document.addEventListener("click", function (e) {
    if (!e.target.closest(".col-concierge-max")) return;
    var aside = document.getElementById("col-concierge");
    if (!aside) return;
    // Toggle based on the actual DOM state, not localStorage, so they never drift.
    var goMax = !aside.classList.contains("is-max");
    localStorage.setItem(KEY, goMax ? "1" : "0");
    apply();
  });
  // afterSettle as well as afterSwap: htmx's settle phase rewrites the swapped
  // element's class to the server-rendered value ~20ms after the swap, which
  // would strip is-max applied at afterSwap.
  document.body.addEventListener("htmx:afterSwap", apply);
  document.body.addEventListener("htmx:afterSettle", apply);
  document.addEventListener("DOMContentLoaded", apply);
})();

// Transcript actions (the header kebab): copy / download the conversation.
//
// The drawer is re-rendered on every htmx swap, so the menu element is replaced
// each turn. We therefore look the element up by id on every interaction rather
// than holding a reference, and toggle open state by class.
(function () {
  function menuEl() {
    return document.getElementById("col-concierge-menu");
  }
  function btnEl() {
    var m = menuEl();
    return m && m.querySelector(".col-concierge-menu-btn");
  }
  function close() {
    var m = menuEl();
    if (!m) return;
    m.classList.remove("is-open");
    var b = btnEl();
    if (b) b.setAttribute("aria-expanded", "false");
    document.removeEventListener("click", outside, true);
    document.removeEventListener("keydown", escClose);
  }
  function open() {
    var m = menuEl();
    if (!m) return;
    m.classList.add("is-open");
    var b = btnEl();
    if (b) b.setAttribute("aria-expanded", "true");
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", escClose);
  }
  function outside(e) {
    var m = menuEl();
    if (m && !m.contains(e.target)) close();
  }
  function escClose(e) {
    if (e.key === "Escape") close();
  }
  window.colConciergeMenuToggle = function () {
    var m = menuEl();
    if (m && m.classList.contains("is-open")) close();
    else open();
  };

  function toast(text) {
    // Basecoat's toaster builds HTML from the description; a message is text.
    var el = document.createElement("div");
    el.textContent = text;
    var description = el.innerHTML;
    document.dispatchEvent(
      new CustomEvent("basecoat:toast", {
        detail: { config: { category: "success", description: description } },
      }),
    );
  }

  // Format an ISO timestamp (data-time) as a readable local "YYYY-MM-DD HH:MM".
  // Falls back to the raw value if it doesn't parse, and to "" when absent.
  function fmtTime(iso) {
    if (!iso) return "";
    var d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    var p = function (n) {
      return (n < 10 ? "0" : "") + n;
    };
    return (
      d.getFullYear() +
      "-" +
      p(d.getMonth() + 1) +
      "-" +
      p(d.getDate()) +
      " " +
      p(d.getHours()) +
      ":" +
      p(d.getMinutes())
    );
  }

  // Build the transcript text. mode 'md' uses each turn's raw markdown source
  // (data-md) with the role label as a heading (### You / ### Concierge) so it's
  // distinct from the **bold** used inside message content; mode 'text' uses the
  // rendered visible text so markdown syntax is stripped. Author labels come from
  // the turn's role span so any future labelling (e.g. a named agent) flows
  // through automatically. Each turn carries its timestamp; the header notes when
  // the transcript was exported.
  function build(mode) {
    var thread = document.getElementById("col-concierge-thread");
    if (!thread) return "";
    var turns = thread.querySelectorAll(".col-concierge-turn");
    var parts = [];
    turns.forEach(function (t) {
      var roleSpan = t.querySelector(".col-concierge-role");
      var author = roleSpan
        ? roleSpan.textContent.trim()
        : t.dataset.role || "";
      var when = fmtTime(t.dataset.time);
      var body;
      if (mode === "text") {
        var bubble =
          t.querySelector(".col-concierge-bubble") || t.querySelector("p");
        body = (bubble ? bubble.textContent : t.dataset.md || "").trim();
      } else {
        body = (t.dataset.md || "").trim();
      }
      if (!body) return;
      if (mode === "text") {
        parts.push(author + (when ? " · " + when : "") + ":\n" + body);
      } else {
        parts.push(
          "### " + author + (when ? " · " + when : "") + "\n\n" + body,
        );
      }
    });
    if (!parts.length) return "";
    var exported = fmtTime(new Date().toISOString());
    if (mode === "text") {
      return (
        "Concierge transcript\nExported " +
        exported +
        "\n\n" +
        parts.join("\n\n") +
        "\n"
      );
    }
    return (
      "# Concierge transcript\n\n_Exported " +
      exported +
      "_\n\n" +
      parts.join("\n\n") +
      "\n"
    );
  }

  function copy(text, label) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(
        function () {
          toast(label);
        },
        function () {
          fallbackCopy(text, label);
        },
      );
    } else {
      fallbackCopy(text, label);
    }
  }
  function fallbackCopy(text, label) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand("copy");
      toast(label);
    } catch (e) {
      /* clipboard unavailable; nothing more we can do */
    }
    document.body.removeChild(ta);
  }
  function download(text) {
    var blob = new Blob([text], { type: "text/markdown;charset=utf-8" });
    var url = URL.createObjectURL(blob);
    var a = document.createElement("a");
    a.href = url;
    a.download = "concierge-transcript.md";
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  }

  // Delegated: the menu items are re-rendered each swap, so bind once on document.
  document.addEventListener("click", function (e) {
    var item = e.target.closest("[data-col-transcript]");
    if (!item) return;
    e.preventDefault();
    var mode = item.getAttribute("data-col-transcript");
    if (mode === "download") {
      download(build("md"));
    } else if (mode === "text") {
      copy(build("text"), "Transcript copied as plain text");
    } else {
      copy(build("md"), "Transcript copied as Markdown");
    }
    colConciergeMenuToggle();
  });

  // Subtle per-message timestamp: styled tooltip (col-tooltip, #385) shown on
  // hover/focus. Set from data-time so it's the viewer's local time — just HH:MM
  // when it's today, with the date prefixed otherwise. Re-applied after each htmx
  // swap since the turns are re-rendered.
  function fmtTimeShort(iso) {
    if (!iso) return "";
    var d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    var now = new Date();
    var p = function (n) {
      return (n < 10 ? "0" : "") + n;
    };
    var hm = p(d.getHours()) + ":" + p(d.getMinutes());
    var sameDay =
      d.getFullYear() === now.getFullYear() &&
      d.getMonth() === now.getMonth() &&
      d.getDate() === now.getDate();
    if (sameDay) return hm;
    return (
      d.getFullYear() +
      "-" +
      p(d.getMonth() + 1) +
      "-" +
      p(d.getDate()) +
      " " +
      hm
    );
  }
  function applyTimes() {
    var thread = document.getElementById("col-concierge-thread");
    if (!thread) return;
    thread
      .querySelectorAll(".col-concierge-turn[data-time]")
      .forEach(function (t) {
        var label = fmtTimeShort(t.dataset.time);
        if (!label) return;
        // Anchor the timestamp tooltip to the small role label, NOT the whole
        // turn — a full-bubble hover target fires a tooltip on every mouse move
        // across a message (the "tooltips everywhere" noise).
        var role = t.querySelector(".col-concierge-role");
        (role || t).setAttribute("data-tooltip", label);
      });
  }
  document.addEventListener("DOMContentLoaded", applyTimes);
  document.body.addEventListener("htmx:afterSettle", applyTimes);
})();

// Click-outside-to-close: the drawer is a transient panel, so a click anywhere
// off it (that isn't the "Ask the Concierge" opener) dismisses it via the same
// Collapse control the × uses, so the server-side open state persists closed.
(function () {
  document.addEventListener("click", function (e) {
    var drawer = document.getElementById("col-concierge");
    if (!drawer || !drawer.classList.contains("is-open")) return;
    if (drawer.contains(e.target)) return;
    if (e.target.closest && e.target.closest(".col-concierge-open")) return;
    var collapse = drawer.querySelector('[aria-label="Collapse"]');
    if (collapse) collapse.click();
  });
})();
