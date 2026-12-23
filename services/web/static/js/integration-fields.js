// Adapter type → credential fields (shared by every page embedding this form).
// Hidden divs' inputs are DISABLED so they don't submit: several adapters
// share field names (token, org), and a hidden empty twin would otherwise
// ride along in the POST ahead of the one the user typed into.
function settingsUpdateIntegrationFields(type) {
  [
    "slack",
    "github",
    "github-repo",
    "jira",
    "s3",
    "email",
    "anthropic",
    "openai",
    "ical",
    "caldav",
  ].forEach(function (t) {
    var el = document.getElementById("int-fields-" + t);
    if (!el) return;
    el.hidden = true;
    el.querySelectorAll("input, select").forEach(function (i) {
      i.disabled = true;
    });
  });
  var btn = document.getElementById("add-integration-btn");
  btn.disabled = !type;
  var show = null;
  if (type === "slack") {
    show = "int-fields-slack";
  } else if (type === "github-discussions" || type === "github-issues") {
    show = "int-fields-github";
  } else if (type === "github-repo") {
    show = "int-fields-github-repo";
  } else if (type === "jira") {
    show = "int-fields-jira";
  } else if (type === "s3") {
    show = "int-fields-s3";
  } else if (type === "email") {
    show = "int-fields-email";
  } else if (type === "anthropic") {
    show = "int-fields-anthropic";
  } else if (type === "openai") {
    show = "int-fields-openai";
  } else if (type === "ical") {
    show = "int-fields-ical";
  } else if (type === "caldav") {
    show = "int-fields-caldav";
  }
  if (show) {
    var el = document.getElementById(show);
    el.hidden = false;
    el.querySelectorAll("input, select").forEach(function (i) {
      i.disabled = false;
    });
  }
}
