// Binding picker (ADR-0070/0097): a <select data-binding-integration> of the
// integrations the caller can bind drives a <input data-container-picker-partner>.
// Picking an integration sets the form's hidden adapter_type and scopes the
// container search to that instance's credentials
// (/integrations/{id}/containers) — so you browse that instance's Slack
// channels / GitHub repos. Adapters without a container list
// (email / github-discussions / jira) just fall back to typing.
(function () {
  var selects = document.querySelectorAll("select[data-binding-integration]");
  if (!selects.length) return;

  function adapterOf(sel) {
    var o = sel.options[sel.selectedIndex];
    return o ? o.getAttribute("data-adapter") || "" : "";
  }
  function suffixFor(adapter) {
    return adapter === "github-issues" ? "/" : "";
  }
  function placeholderFor(adapter) {
    switch (adapter) {
      case "slack":
        return "Search your channels…";
      case "github-issues":
        return "Search your repos, then add /issue-number";
      case "github-discussions":
        return "Search repositories, then pick a category…";
      case "jira":
        return "Search your JIRA projects…";
      case "email":
        return "Type the list address (e.g. list@example.com)";
      default:
        return "Type the container reference";
    }
  }

  // Sync the hidden adapter_type, reset the container input, and tailor its
  // placeholder so each adapter's field explains what to type.
  selects.forEach(function (s) {
    s.addEventListener("change", function () {
      var form = s.form;
      var a = adapterOf(s);
      var hidden = form.querySelector("[data-binding-adapter]");
      if (hidden) hidden.value = a;
      var ci = form.querySelector("input[data-container-picker-partner]");
      if (ci) {
        ci.value = "";
        ci.placeholder = placeholderFor(a);
      }
    });
  });

  var menu = document.createElement("ul");
  menu.className = "col-mention-menu";
  menu.style.display = "none";
  document.body.appendChild(menu);
  var active = null,
    items = [],
    sel = -1,
    timer = null;

  function hide() {
    menu.style.display = "none";
    active = null;
    items = [];
    sel = -1;
  }
  function place(input) {
    var r = input.getBoundingClientRect();
    menu.style.left = window.scrollX + r.left + "px";
    menu.style.top = window.scrollY + r.bottom + "px";
    menu.style.width = r.width + "px";
  }
  function integrationSelect(input) {
    return (
      input.form && input.form.querySelector("select[data-binding-integration]")
    );
  }
  function render(input) {
    menu.innerHTML = "";
    if (!items.length) {
      hide();
      return;
    }
    items.forEach(function (c, i) {
      var li = document.createElement("li");
      var name = document.createElement("strong");
      name.textContent = c.Name || c.Ref;
      li.appendChild(name);
      if (c.Ref && c.Ref !== (c.Name || "")) {
        var ref = document.createElement("small");
        ref.textContent = " " + c.Ref;
        ref.style.color = "var(--pico-muted-color)";
        li.appendChild(ref);
      }
      if (i === sel) li.className = "is-active";
      li.addEventListener("mousedown", function (e) {
        e.preventDefault();
        choose(i, input);
      });
      menu.appendChild(li);
    });
    place(input);
    menu.style.display = "block";
  }
  function choose(i, input) {
    if (i < 0 || i >= items.length) return;
    var s = integrationSelect(input);
    var a = s ? adapterOf(s) : "";
    input.value = items[i].Ref + suffixFor(a);
    hide();
    input.focus();
    var end = input.value.length;
    input.setSelectionRange(end, end);
    // Two-stage discussions picker: picking the repo immediately lists its
    // categories — no extra keystroke needed.
    if (a === "github-discussions" && input.value.indexOf("#") === -1) {
      active = input;
      search(input);
    }
  }
  function search(input) {
    var s = integrationSelect(input);
    var id = s ? s.value : "";
    if (!id) {
      hide();
      return;
    }
    var q = input.value.trim();
    var url =
      "/integrations/" + encodeURIComponent(id) + "/containers?page_size=8";
    if (q) url += "&name_filter=" + encodeURIComponent(q);
    fetch(url, { headers: { Accept: "application/json" } })
      .then(function (res) {
        return res.ok ? res.json() : null;
      })
      .then(function (data) {
        if (!data || active !== input) {
          hide();
          return;
        }
        items = (data.containers || []).slice(0, 8);
        sel = items.length ? 0 : -1;
        render(input);
      })
      .catch(hide);
  }
  function onInput(e) {
    active = e.target;
    clearTimeout(timer);
    timer = setTimeout(function () {
      search(active);
    }, 250);
  }
  function onKey(e) {
    if (menu.style.display === "none" || active !== e.target) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      sel = (sel + 1) % items.length;
      render(active);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      sel = (sel - 1 + items.length) % items.length;
      render(active);
    } else if (e.key === "Enter") {
      if (sel >= 0) {
        e.preventDefault();
        choose(sel, active);
      }
    } else if (e.key === "Escape") {
      hide();
    }
  }
  document
    .querySelectorAll("input[data-container-picker-partner]")
    .forEach(function (input) {
      input.setAttribute("autocomplete", "off");
      input.addEventListener("input", onInput);
      input.addEventListener("focus", onInput);
      input.addEventListener("keydown", onKey);
      input.addEventListener("blur", function () {
        setTimeout(hide, 150);
      });
    });
})();
