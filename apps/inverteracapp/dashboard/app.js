"use strict";

(() => {
  const get = id => document.getElementById(id);
  const text = (id, value) => {
    if (get(id).textContent !== value) get(id).textContent = value;
  };
  const chart = get("chart");
  const runsControl = get("runs");
  const olderRuns = get("older-runs");
  const instance = decodeURIComponent(location.pathname.split("/")[2]);
  const endpoint = `/api/apps/${encodeURIComponent(instance)}/dashboard-status`;
  const modes = {off: "AC off", heat: "Heating", cool: "Cooling", other: "Other HVAC mode", unknown: "AC state unavailable"};
  const phases = {idle: "Monitoring", starting: "Awaiting start confirmation", running: "Cycle running",
    stopping: "Verifying OFF", paused: "OFF pause", failed: "Awaiting confirmed OFF"};
  const outcomes = {
    cool: "Cooling requested", heat: "Heating requested", no_request: "No eligible request",
    not_off: "AC did not report OFF", readings_unavailable: "Waiting for fresh readings",
    thresholds_unmet: "Stayed off · Start thresholds unmet", command_error: "Could not request a start",
    profile_unavailable: "Profile unavailable", clock_error: "Could not read the app clock"
  };
  const hour = 3_600_000;
  const temperature = value => value == null ? "—" : `${value.toFixed(1)}°C`;
  let latest, from, until, clock, preciseClock, selectedKey, controlsKey;
  let segments = [];
  let runs = [];

  function duration(milliseconds, detailed = false) {
    const seconds = Math.floor(milliseconds / 1000);
    if (seconds === 0) return "< 1 sec";
    const parts = [];
    if (seconds >= 3600) parts.push(`${Math.floor(seconds / 3600)}h`);
    const minutes = Math.floor(seconds / 60) % 60;
    if (minutes > 0) parts.push(`${minutes}m`);
    if (seconds % 60 && (detailed || seconds < 60)) parts.push(`${seconds % 60}s`);
    return parts.join(" ");
  }

  function modeTimeline(entries) {
    const history = [];
    const first = entries[0] ? Date.parse(entries[0].at) : until;
    if (first > from) history.push({mode: "unknown", start: from, end: first});
    entries.forEach((entry, index) => {
      const observedAt = Date.parse(entry.at);
      const start = Math.max(from, observedAt);
      const next = entries[index + 1];
      const end = next ? Date.parse(next.at) : until;
      if (end < start || (next && end === start)) return;
      const previous = entries[index - 1]?.mode;
      history.push({
        ...entry, key: `${entry.at}/${entry.mode}`, start, end, observedAt, next: next?.mode, startCheck: entry.start,
        knownStart: Boolean(entry.start || (previous && previous !== "unknown"))
      });
    });
    return history;
  }

  function seriesPath(points, x, y) {
    const steps = [];
    let active = false;
    for (const [offset, value] of points) {
      const position = x(from + offset);
      if (active) steps.push(`H${position}`);
      if (value === null) {
        active = false;
      } else {
        const height = y(value);
        steps.push(active ? `V${height}` : `M${position},${height}`);
        active = true;
      }
    }
    if (active) steps.push(`H${x(until)}`);
    return steps.join(" ");
  }

  function drawChart(run) {
    const width = chart.clientWidth;
    if (!latest || width < 100) return;
    const {indoor, outdoor, limits} = latest;
    const left = 44;
    const right = width - 9;
    const x = time => left + (time - from) / (until - from) * (right - left);
    const guides = [limits.heat_below, limits.cool_above];
    const values = [...guides, ...[indoor, outdoor].flatMap(series =>
      [series.current, ...series.points.map(point => point[1])].filter(value => value !== null))];
    const scale = Math.max(1, ...values.map(Math.abs));
    const normalized = values.map(value => value / scale);
    const min = Math.min(...normalized);
    const max = Math.max(...normalized);
    const padding = Math.max(0.5 / scale, (max - min) * .09);
    const bottom = min - padding;
    const top = max + padding;
    const y = value => 12 + (top - value / scale) / (top - bottom) * 132;
    const ticks = Array.from({length: 5}, (_, i) => {
      const value = (bottom + i / 4 * (top - bottom)) * scale;
      return Number.isFinite(value) ? value : null;
    }).filter(value => value !== null);
    const times = width < 410 ? [from, from + 12 * hour, until] : [from, from + 6 * hour, from + 12 * hour, from + 18 * hour, until];
    const tracks = [["cool", "Cool", 160], ["heat", "Heat", 181]];
    chart.setAttribute("viewBox", `0 0 ${width} 224`);
    chart.innerHTML = `
      <defs><pattern id="mode-gap" patternUnits="userSpaceOnUse" width="5" height="5" patternTransform="rotate(40)">
        <line class="hatch" x1="0" x2="0" y1="0" y2="5" stroke-width="2"/>
      </pattern></defs>
      ${run ? `<rect class="selection" x="${x(run.start)}" y="12" width="${x(run.end) - x(run.start)}" height="186"/>` : ""}
      ${ticks.map(value => `
        <line class="grid" x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}"/>
        <text x="${left - 7}" y="${y(value) + 4}" text-anchor="end">${Math.abs(value) < 1000 ? value.toFixed(1) : value.toExponential(0)}°</text>`).join("")}
      ${guides.map(value => `<line class="guide" x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}"/>`).join("")}
      <path class="outdoor" d="${seriesPath(outdoor.points, x, y)}"/>
      <path class="indoor" d="${seriesPath(indoor.points, x, y)}"/>
      ${[["outdoor", outdoor], ["indoor", indoor]].map(([name, series]) => series.current === null ? "" :
        `<circle class="${name}-now" cx="${right}" cy="${y(series.current)}" r="3"/>`).join("")}
      ${tracks.map(([mode, label, top]) => `
        <text x="${left - 7}" y="${top + 9}" text-anchor="end">${label}</text>
        <rect class="track" x="${left}" y="${top}" width="${right - left}" height="10" rx="3"/>
        ${segments.filter(segment => segment.mode === "unknown" || segment.mode === mode).map(segment => `
          <rect ${segment.mode === mode ? `class="${mode}"` : 'fill="url(#mode-gap)"'}
            x="${x(segment.start)}" y="${top}" width="${x(segment.end) - x(segment.start)}" height="10"/>`).join("")}`).join("")}
      ${times.map(time => {
        const label = time === until ? "Now" : clock.format(time);
        const anchor = time === from ? "start" : time === until ? "end" : "middle";
        return `<line class="grid" x1="${x(time)}" x2="${x(time)}" y1="196" y2="201"/>
          <text x="${x(time)}" y="217" text-anchor="${anchor}">${label}</text>`;
      }).join("")}`;
  }

  function timingLabel(run) {
    const end = run.next ? clock.format(run.end) : "Now";
    return `${modes[run.mode]} ${clock.format(run.start)}–${end}`;
  }

  function checkReadings(check) {
    return [check.indoor != null ? `${temperature(check.indoor)} inside` : "",
      check.outdoor != null ? `${temperature(check.outdoor)} outside` : ""].filter(Boolean).join(", ");
  }

  function showDetails(run) {
    get("run-detail").hidden = !run;
    if (!run) return;
    const start = run.start === run.observedAt && run.knownStart ? preciseClock.format(run.start) :
      `Observed from ${preciseClock.format(run.start)}`;
    const startCheck = run.startCheck;
    const threshold = run.mode === "cool" ? startCheck?.limits.cool_above : startCheck?.limits.heat_below;
    text("started", startCheck ? `${start} · ${checkReadings(startCheck)} · Both ${run.mode === "cool" ? "above" : "below"} ${temperature(threshold)} (${startCheck.limits.name})`
      : start);
    const reason = run.stop_reason && run.next === "off" ? `App stop · ${run.stop_reason}` : {
      off: "AC reported OFF", unknown: "Observation lost", other: "HVAC mode changed",
      cool: "Switched to cooling", heat: "Switched to heating"
    }[run.next];
    const elapsed = duration(run.end - run.start, true);
    text("stopped", run.next ? `${preciseClock.format(run.end)} · ${elapsed} observed · ${reason}`
      : `${modes[run.mode]} · ${elapsed} observed${run.stop_reason ? ` · App stop decision (${run.stop_reason})` : ""}`);
    const check = run.recheck;
    if (!check) {
      text("rechecked", run.next ? "No recorded recheck" : "—");
      return;
    }
    const limitText = check.limits && check.outcome === "thresholds_unmet"
      ? ` · Heat below ${temperature(check.limits.heat_below)} / cool above ${temperature(check.limits.cool_above)}` : "";
    text("rechecked", [preciseClock.format(Date.parse(check.at)), outcomes[check.outcome],
      checkReadings(check)].filter(Boolean).join(" · ") + limitText);
  }

  function selectedRun() { return runs.find(run => run.key === selectedKey) ?? runs[0]; }

  function renderSelection() {
    const run = selectedRun();
    for (const button of runsControl.children) button.setAttribute("aria-pressed", String(button.value === run?.key));
    olderRuns.value = runs.slice(3).includes(run) ? run.key : "";
    showDetails(run);
    drawChart(run);
  }

  function renderRunControls() {
    const labels = runs.map(timingLabel);
    const key = JSON.stringify(runs.map((run, i) => [run.key, labels[i]]));
    if (key !== controlsKey) {
      controlsKey = key;
      const focused = document.activeElement?.parentElement === runsControl ? document.activeElement.value : null;
      runsControl.replaceChildren(...runs.slice(0, 3).map((run, i) => {
        const button = document.createElement("button");
        button.type = "button";
        button.value = run.key;
        button.textContent = labels[i];
        return button;
      }));
      if (focused !== null) [...runsControl.children].find(button => button.value === focused)?.focus();
      const placeholder = new Option("Choose a run", "");
      placeholder.disabled = true;
      olderRuns.replaceChildren(placeholder, ...runs.slice(3).map((run, i) => new Option(labels[i + 3], run.key)));
      get("older").hidden = runs.length <= 3;
    }
    renderSelection();
  }

  function render(snapshot) {
    latest = snapshot;
    from = Date.parse(snapshot.window_start);
    until = Date.parse(snapshot.as_of);
    const timeZone = snapshot.timezone === "Local" ? undefined : snapshot.timezone;
    const format = {timeZone, hour: "2-digit", minute: "2-digit", hourCycle: "h23"};
    clock = new Intl.DateTimeFormat(undefined, format);
    preciseClock = new Intl.DateTimeFormat(undefined, {...format, second: "2-digit"});
    text("mode", modes[snapshot.mode]);
    text("phase", [phases[snapshot.phase], snapshot.requested_profile].filter(Boolean).join(" · "));
    for (const name of ["indoor", "outdoor"]) {
      const reading = snapshot[name];
      text(name, reading.current === null ? "Unknown" : temperature(reading.current));
      text(`${name}-freshness`, "Awaiting fresh reading for control");
      get(`${name}-freshness`).hidden = reading.current === null || reading.fresh;
    }
    for (const extreme of ["high", "low"]) {
      const reading = snapshot.indoor[extreme];
      text(extreme, temperature(reading?.value));
      text(`${extreme}-time`, reading ? `at ${clock.format(Date.parse(reading.at))}` : "No reading");
    }
    const limits = snapshot.limits;
    text("limits", `Current ${limits.name} profile · Both below ${temperature(limits.heat_below)} to heat or above ${temperature(limits.cool_above)} to cool`);
    segments = modeTimeline(snapshot.modes);
    runs = segments.filter(segment => segment.mode === "cool" || segment.mode === "heat").reverse();
    if (!runs.some(run => run.key === selectedKey)) selectedKey = undefined;
    const total = mode => runs.filter(run => run.mode === mode).reduce((sum, run) => sum + run.end - run.start, 0);
    const parts = [["cool", "cooling"], ["heat", "heating"]].filter(([mode]) => total(mode) > 0)
      .map(([mode, label]) => `${duration(total(mode))} ${label}`);
    text("runtime", parts.join(" · ") || (runs.length ? "" : "No observed heat or cool runs"));
    const modeGap = segments.some(segment => segment.mode === "unknown" && segment.start < segment.end);
    const heatIndexGap = [snapshot.indoor, snapshot.outdoor].some(series => series.points[0]?.[0] !== 0 ||
      series.points.some(([, value]) => value === null));
    const other = segments.some(segment => segment.mode === "other");
    text("coverage", [modeGap ? "Hatched areas show unknown AC state" : "",
      heatIndexGap ? "Partial heat-index history" : "", other ? "Other HVAC modes also observed" : ""].filter(Boolean).join(" · "));
    get("coverage").hidden = !modeGap && !heatIndexGap && !other;
    get("updated").dateTime = snapshot.as_of;
    text("updated", `Updated ${preciseClock.format(until)}`);
    get("updated").hidden = get("status").hidden = get("snapshot").hidden = false;
    renderRunControls();
  }

  async function refresh() {
    try {
      const response = await fetch(endpoint, {cache: "no-store", signal: AbortSignal.timeout(8000)});
      if (!response.ok) throw new Error(response.status === 503 ? "Waiting for live readings…" : "Could not load inverter AC status");
      render(await response.json());
      get("connection").hidden = true;
    } catch (error) {
      text("connection", latest ? "Live updates paused · Showing last snapshot" : error.message);
      get("connection").hidden = false;
    } finally {
      window.setTimeout(refresh, 5000);
    }
  }

  runsControl.addEventListener("click", event => {
    if (event.target.tagName !== "BUTTON") return;
    selectedKey = event.target.value;
    renderSelection();
  });
  olderRuns.addEventListener("change", () => {
    selectedKey = olderRuns.value;
    renderSelection();
  });
  new ResizeObserver(() => drawChart(selectedRun())).observe(chart);
  refresh();
})();
