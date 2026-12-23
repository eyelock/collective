// Store create-form backend toggle — shared by stores.html (legacy
// explicit-slug page) and the Spines page's Store tab (ADR-0180 S4). Each
// page still embeds its own `colGhRepos` var (server-rendered per-integration
// repo lists — the browser has no gateway auth) right before calling
// colStoreBackend('native')/colStoreGithubRepos(0) to prime the form.

// Show only the selected backend's fields, and disable the OTHER backend's
// partner_integration_id select so the form submits a single value (two
// selects share the name across the github + s3 blocks).
function colStoreBackend(v) {
  var gh = document.getElementById("col-gh-fields");
  var s3 = document.getElementById("col-s3-fields");
  if (gh) gh.style.display = v === "github-repo" ? "block" : "none";
  if (s3) s3.style.display = v === "s3" ? "block" : "none";
  document.querySelectorAll("select[data-backend]").forEach(function (sel) {
    sel.disabled = sel.getAttribute("data-backend") !== v;
  });
}

// Repopulate the repo <select> for the chosen integration from the embedded
// list, always appending a "type a repo manually" sentinel so a repo the API
// didn't list (or a failed listing) is still reachable.
function colStoreGithubRepos(idx) {
  var sel = document.getElementById("col-gh-repo");
  if (!sel) return;
  var repos = (window.colGhRepos && window.colGhRepos[idx]) || [];
  sel.innerHTML = "";
  repos.forEach(function (r) {
    var o = document.createElement("option");
    o.value = r.value;
    o.textContent = r.label;
    sel.appendChild(o);
  });
  var other = document.createElement("option");
  other.value = "__manual__";
  other.textContent = repos.length
    ? "Other — type a repo manually…"
    : "Type a repo manually…";
  sel.appendChild(other);
  colStoreRepoManual();
}

// Toggle between the repo <select> and the free-text fallback so exactly ONE
// control named "repo" submits (disabled controls don't post): the sentinel
// reveals the text input and disables the select; otherwise the select wins.
function colStoreRepoManual() {
  var sel = document.getElementById("col-gh-repo");
  var wrap = document.getElementById("col-gh-repo-manual-wrap");
  var manual = document.getElementById("col-gh-repo-manual");
  if (!sel || !manual) return;
  var isManual = sel.value === "__manual__";
  if (wrap) wrap.style.display = isManual ? "block" : "none";
  manual.disabled = !isManual;
  sel.disabled = isManual;
}
