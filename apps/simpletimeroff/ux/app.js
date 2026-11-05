"use strict";
const $ = id => document.getElementById(id);
const id = decodeURIComponent(location.pathname.split("/")[2]);
const apiBase = "/api/apps/" + encodeURIComponent(id);
let busy = false, polling = false, refreshError = false;
$("app-id").textContent = id;
async function api(path, method = "GET") {
  const response = await fetch(path, {method, headers:{"X-AppdGo":"1"}});
  const data = await response.json();
  if (!response.ok) throw new Error(data.error || `Request failed (${response.status})`);
  return data;
}
function notice(message, error = false) {
  $("notice").textContent = message;
  $("notice").classList.toggle("error", error);
  $("notice").hidden = !message;
}
function render(status, runtime) {
  $("status").textContent = status.running ? "Counting down" : "Idle";
  $("deadline").textContent = status.running
    ? "Turns off at " + new Intl.DateTimeFormat(undefined, {dateStyle:"medium",timeStyle:"medium",timeZone:runtime.timezone || "UTC"}).format(new Date(status.timer.deadline))
    : "No countdown running";
  const input = status.states.find(state => state.entity_id === status.config.input_start);
  const duration = status.states.find(state => state.entity_id === status.config.input_time);
  $("duration").textContent = `Duration: ${duration?.usable ? duration.value + " minutes" : "waiting for the duration input"}. Timezone: ${runtime.timezone || "UTC"}.`;
  $("start").disabled = busy || status.running || !input?.usable || !duration?.usable || !runtime.ready;
  $("cancel").disabled = busy || !status.running;
  $("entities").replaceChildren();
  for (const entity of [status.config.input_start, status.config.input_time, ...status.config.switchs]) {
    const state = status.states.find(value => value.entity_id === entity);
    const row = document.createElement("tr");
    const role = entity === status.config.input_start ? "Start input" : entity === status.config.input_time ? "Duration input" : "Switch";
    for (const text of [role, entity, state?.usable ? state.value : "Unavailable"]) {
      const cell = document.createElement("td"); cell.textContent = text; row.append(cell);
    }
    $("entities").append(row);
  }
}
async function refresh() {
  if (polling) return; polling = true;
  try {
    const [status, runtime] = await Promise.all([api(apiBase + "/status"), api("/api/runtime/status")]);
    render(status, runtime);
    if (refreshError) { notice(""); refreshError = false; }
  } catch (error) {
    $("status").textContent = "Waiting for Home Assistant";
    $("deadline").textContent = "Check your connection and configured inputs in Settings.";
    $("start").disabled = true;
    $("cancel").disabled = true;
    notice(error.message, true);
    refreshError = true;
  } finally { polling = false; }
}
for (const action of ["start", "cancel"]) {
  $(action).addEventListener("click", async () => {
    if (busy) return; busy = true;
    $("start").disabled = $("cancel").disabled = true;
    try {
      const response = await api(apiBase + "/" + action, "POST");
      notice(action === "cancel" ? "Countdown cancelled." : response.operation_id ? "Start requested. The countdown begins when the input is observed on." : "Countdown started.");
    } catch (error) { notice(error.message, true); }
    finally { busy = false; await refresh(); }
  });
}
refresh(); setInterval(refresh, 2000);
