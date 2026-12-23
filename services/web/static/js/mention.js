// @mention autocomplete. Works on any textarea[data-mention]: type "@" to tag a
// member or an agent. Candidates are fetched once from /mention-candidates
// (cached for the page) and carry a kind the dropdown shows, so you can tell a
// person from an agent.
(function () {
  // Event delegation — listeners on document survive htmx outerHTML swaps, so
  // dynamically re-rendered textareas (e.g. the concierge drawer) get the same
  // behaviour as static page textareas without any per-element wiring.

  // Lazy, cached fetch of [{handle, kind}]. Shared by every wired textarea.
  var cache = null,
    pending = null;
  function load() {
    if (cache) return Promise.resolve(cache);
    if (pending) return pending;
    pending = fetch("/mention-candidates", {
      headers: { Accept: "application/json" },
    })
      .then(function (r) {
        return r.ok ? r.json() : { candidates: [] };
      })
      .then(function (d) {
        cache = (d && d.candidates) || [];
        return cache;
      })
      .catch(function () {
        cache = [];
        return cache;
      });
    return pending;
  }

  var menu = document.createElement("ul");
  menu.className = "col-mention-menu";
  menu.style.display = "none";
  document.body.appendChild(menu);
  var active = null,
    items = [],
    sel = -1,
    tokenStart = -1;

  function hide() {
    menu.style.display = "none";
    active = null;
    items = [];
    sel = -1;
    tokenStart = -1;
  }

  function render(matches, ta) {
    items = matches;
    menu.innerHTML = "";
    matches.forEach(function (c, i) {
      var li = document.createElement("li");
      var name = document.createElement("span");
      name.textContent = "@" + c.handle;
      li.appendChild(name);
      var kind = document.createElement("small");
      kind.className = "col-mention-kind";
      kind.textContent = c.kind === "agent" ? "agent" : "member";
      li.appendChild(kind);
      if (i === sel) li.className = "is-active";
      li.addEventListener("mousedown", function (e) {
        e.preventDefault();
        choose(i, ta);
      });
      menu.appendChild(li);
    });
    var r = ta.getBoundingClientRect();
    menu.style.left = window.scrollX + r.left + "px";
    menu.style.top = window.scrollY + r.bottom + "px";
    menu.style.width = r.width + "px";
    menu.style.display = "block";
  }

  function choose(i, ta) {
    if (i < 0 || i >= items.length) return;
    var before = ta.value.slice(0, tokenStart);
    var after = ta.value.slice(ta.selectionStart);
    var insert = "@" + items[i].handle + " ";
    ta.value = before + insert + after;
    var pos = (before + insert).length;
    ta.setSelectionRange(pos, pos);
    hide();
    // In the concierge, a leading @agent-name with nothing before it auto-
    // submits (pure target-switch — equivalent to clicking "Ask this agent").
    // Mid-sentence @mentions just complete the token and leave focus in the box.
    var form = ta.closest(".col-concierge-form");
    if (form && before === "" && items[i].kind === "agent") {
      form.requestSubmit();
    } else {
      ta.focus();
    }
  }

  function onInput(e) {
    var ta = e.target;
    var upto = ta.value.slice(0, ta.selectionStart);
    var m = /(^|\s)@([\w-]*)$/.exec(upto);
    if (!m) {
      hide();
      return;
    }
    var start = ta.selectionStart - m[2].length - 1;
    var q = m[2].toLowerCase();
    load().then(function (candidates) {
      // Bail if the caret moved off the token while we were loading.
      if (document.activeElement !== ta) return;
      var matches = candidates
        .filter(function (c) {
          return c.handle.toLowerCase().indexOf(q) === 0;
        })
        .slice(0, 8);
      if (!matches.length) {
        hide();
        return;
      }
      active = ta;
      sel = 0;
      tokenStart = start;
      render(matches, ta);
    });
  }

  function onKey(e) {
    if (menu.style.display === "none" || active !== e.target) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      sel = (sel + 1) % items.length;
      render(items, active);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      sel = (sel - 1 + items.length) % items.length;
      render(items, active);
    } else if (e.key === "Enter" || e.key === "Tab") {
      e.preventDefault();
      choose(sel, active);
    } else if (e.key === "Escape") {
      hide();
    }
  }

  document.addEventListener("input", function (e) {
    if (e.target.matches && e.target.matches("textarea[data-mention]"))
      onInput(e);
  });
  document.addEventListener("keydown", function (e) {
    if (e.target.matches && e.target.matches("textarea[data-mention]"))
      onKey(e);
  });
  // blur doesn't bubble — use capture so the document listener fires.
  document.addEventListener(
    "blur",
    function (e) {
      if (e.target.matches && e.target.matches("textarea[data-mention]"))
        setTimeout(hide, 150);
    },
    true,
  );
})();
