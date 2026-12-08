"use strict";

const instance = location.pathname.split("/")[2];
const statusPath = "/api/apps/" + encodeURIComponent(decodeURIComponent(instance)) + "/status";
const set = (id, text) => { document.getElementById(id).textContent = text; };
const number = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });

async function refresh() {
  try {
    const response = await fetch(statusPath, { cache: "no-store" });
    if (!response.ok) throw new Error("Status unavailable");
    const status = await response.json();
    const time = value => value ? new Date(value).toLocaleString(undefined, {
      timeZone: status.timezone || undefined,
    }) : "—";
    const phases = {
      waiting: "Waiting for an eligible heating window",
      measuring: "Measuring " + status.mode + " heating until " + time(status.window_end),
      checking_meter: "Checking the water meter",
    };
    set("status", status.restored ? phases[status.phase] : "Loading saved readings");
    set("discarded", status.last_rejection || "—");
    set("evening", time(status.next_evening));
    for (const mode of ["electric", "solar"]) {
      const sample = status.latest?.find(reading => reading.mode === mode);
      set(mode, sample ? number.format(sample.score) + " °C/h · " + time(sample.measured_at) : "No valid measurement yet");
    }
  } catch {
    set("status", "Boiler monitor status unavailable");
  } finally {
    setTimeout(refresh, 5000);
  }
}

refresh();
