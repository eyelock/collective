// Credential kind → cred-fields div (ADR-0180 S3/S5). Same disable-the-others
// dance as integration-fields.js's settingsUpdateIntegrationFields, applied
// per KIND — one div per kind, not per legacy adapter (github's three adapter
// types shared one kind and one div; the kind IS what's submitted now).
function spinesUpdateCredentialFields(kind) {
  document.querySelectorAll('[id^="cred-fields-"]').forEach(function (el) {
    el.hidden = true;
    el.querySelectorAll("input, select").forEach(function (i) {
      i.disabled = true;
    });
  });
  var btn = document.getElementById("add-credential-btn");
  if (btn) btn.disabled = !kind;

  if (!kind) return;

  var show = document.getElementById("cred-fields-" + kind);
  if (show) {
    show.hidden = false;
    show.querySelectorAll("input, select").forEach(function (i) {
      i.disabled = false;
    });
  }
}
