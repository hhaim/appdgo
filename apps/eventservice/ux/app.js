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
async function refresh() {
  if (polling) return; polling = true;
  try {
    const [status, runtime] = await Promise.all([api(apiBase + "/status"), api("/api/runtime/status")]);
    $("result").textContent = status.last_status || "No service result yet";
    $("trigger").disabled = busy || !runtime.ready;
    $("details").replaceChildren();
    for (const [label, value] of [["Event",status.event_type],["Service",status.service],["Target",status.entity_id],["Daily schedule",status.at ? status.at + " · " + runtime.timezone : "Not scheduled"],["Attempts",status.invocations]]) {
      const term = document.createElement("dt"), definition = document.createElement("dd");
      term.textContent = label; definition.textContent = value;
      $("details").append(term, definition);
    }
    if (refreshError) { notice(""); refreshError = false; }
  } catch (error) { $("trigger").disabled = true; $("result").textContent = "Waiting for Home Assistant"; notice(error.message, true); refreshError = true; }
  finally { polling = false; }
}
$("trigger").addEventListener("click", async () => {
  if (busy) return; busy = true; $("trigger").disabled = true;
  try {
    const response = await api(apiBase + "/trigger", "POST");
    notice("Service requested. Its result will appear above.");
    const operation = await api("/api/operations/" + encodeURIComponent(response.operation_id));
    if (operation.error) notice(operation.error, true);
  } catch (error) { notice(error.message, true); }
  finally { busy = false; await refresh(); }
});
refresh(); setInterval(refresh, 2000);
