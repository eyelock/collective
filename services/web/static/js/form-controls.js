// Show/hide toggle for sensitive inputs marked [data-reveal] (token + secret
// fields on /admin and the integrations form). Inserts a small text button
// after each that flips the input between password and text. The button only
// appears once the field has a value — on an empty field there is nothing to
// reveal, so a visible "Show" there just looks broken.
(function () {
  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("input[data-reveal]").forEach(function (input) {
      var btn = document.createElement("button");
      btn.type = "button";
      btn.className = "col-reveal";
      btn.textContent = "Show";
      btn.setAttribute("aria-label", "Show value");
      input.insertAdjacentElement("afterend", btn);
      function sync() {
        if (input.value) {
          btn.style.display = "";
        } else {
          btn.style.display = "none";
          input.type = "password";
          btn.textContent = "Show";
        }
      }
      sync();
      input.addEventListener("input", sync);
      btn.addEventListener("click", function () {
        var reveal = input.type === "password";
        input.type = reveal ? "text" : "password";
        btn.textContent = reveal ? "Hide" : "Show";
      });
    });
  });
})();
// Copy-to-clipboard for [data-copy-input] buttons — copies the value of the
// sibling <input> within the same .col-copyrow. Used for the inbound webhook
// URLs on /admin.
(function () {
  document.addEventListener("click", function (e) {
    var btn = e.target.closest("[data-copy-input]");
    if (!btn) return;
    var row = btn.closest(".col-copyrow") || btn.parentElement;
    var input = row && row.querySelector("input");
    if (!input) return;
    var done = function () {
      var label = btn.textContent;
      btn.textContent = "Copied";
      setTimeout(function () {
        btn.textContent = label;
      }, 1200);
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(input.value).then(done, function () {
        input.select();
      });
    } else {
      input.select();
      try {
        document.execCommand("copy");
        done();
      } catch (err) {
        /* manual copy */
      }
    }
  });
})();
// Generate-a-secret for [data-gen-secret] buttons — fills the sibling input
// with 32 hex chars. Webhook secrets are user-INVENTED (unlike tokens, which
// come from the external system), so this kills the "what do I put here"
// moment; the value is revealed so it can be read or copied straight into
// the external system's webhook form.
(function () {
  document.addEventListener("click", function (e) {
    var btn = e.target.closest("[data-gen-secret]");
    if (!btn) return;
    var row = btn.closest(".col-copyrow") || btn.parentElement;
    var input = row && row.querySelector("input");
    if (!input) return;
    var bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    input.value = Array.from(bytes, function (b) {
      return b.toString(16).padStart(2, "0");
    }).join("");
    input.type = "text";
  });
})();

// Generic client-side list filter. <input data-list-search="#target"> filters
// the target container's rows as you type: a table's tbody rows, or any
// container's [data-search-item] children. Optional [data-search-empty]
// sibling shows when a query matches nothing. Server-side search is a
// separate, dedicated follow-up.
(function () {
  function itemsOf(container) {
    // Explicitly-marked items win (card lists, and tables with nested tables
    // where a bare tbody lookup would grab the wrong rows).
    var marked = container.querySelectorAll("[data-search-item]");
    if (marked.length) return Array.prototype.slice.call(marked);
    var tb = container.querySelector("tbody");
    if (tb)
      return Array.prototype.filter.call(tb.children, function (el) {
        return el.tagName === "TR";
      });
    return [];
  }
  function wire(input) {
    var container = document.querySelector(
      input.getAttribute("data-list-search"),
    );
    if (!container) return;
    // Most search boxes have no empty-state element, and querySelector throws
    // on an empty selector.
    var emptySelector = input.getAttribute("data-search-empty");
    var empty = emptySelector ? document.querySelector(emptySelector) : null;
    input.addEventListener("input", function () {
      var q = input.value.trim().toLowerCase();
      var shown = 0;
      itemsOf(container).forEach(function (el) {
        var match = !q || el.textContent.toLowerCase().indexOf(q) !== -1;
        el.style.display = match ? "" : "none";
        if (match) shown++;
      });
      if (empty) empty.style.display = shown === 0 && q ? "" : "none";
    });
  }
  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("input[data-list-search]").forEach(wire);
  });
})();
