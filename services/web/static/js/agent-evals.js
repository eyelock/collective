// Adding and removing cases, assertions and checks in an agent's eval suite
// editor (partials/agent_evals.html). Delegated, because htmx swaps the editor
// in after load.
(function () {
  var added = 0;

  function copy(template, into, key) {
    var html = template.innerHTML;
    if (key) html = html.split("__KEY__").join(key);
    into.insertAdjacentHTML("beforeend", html);
    var el = into.lastElementChild;
    var field = el.querySelector("textarea, input:not([type=hidden])");
    if (field) field.focus();
  }

  document.addEventListener("click", function (e) {
    var button = e.target.closest("button");
    var editor = button && button.closest("#agent-eval-editor");
    if (!editor) return;
    if (button.hasAttribute("data-eval-add-case")) {
      var cases = editor.querySelector("[data-eval-cases]");
      if (cases.children.length >= Number(cases.dataset.max)) return;
      added += 1;
      copy(
        editor.querySelector("[data-eval-case-template]"),
        cases,
        "n" + added,
      );
    } else if (button.hasAttribute("data-eval-remove-case")) {
      button.closest("[data-eval-case]").remove();
    } else if (button.hasAttribute("data-eval-add-row")) {
      var kind = button.getAttribute("data-eval-add-row");
      var card = button.closest("[data-eval-case]");
      copy(
        card.querySelector('[data-eval-row-template="' + kind + '"]'),
        card.querySelector('[data-eval-rows="' + kind + '"]'),
      );
    } else if (button.hasAttribute("data-eval-remove-row")) {
      button.closest("[data-eval-row]").remove();
    }
  });
})();
