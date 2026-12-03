"use strict";

(() => {
  const get = name => document.getElementById(`hs-${name}`);
  const setText = (name, value) => {
    const element = get(name);
    if (element.textContent !== value) element.textContent = value;
  };
  const chart = get("chart");
  const runButtons = get("runs");
  const olderRuns = get("older-runs");
  const instance = decodeURIComponent(location.pathname.split("/")[2]);
  const endpoint = `/api/apps/${encodeURIComponent(instance)}/dashboard-status`;
  const phases = {disabled: "Automation disabled", monitoring: "Automation monitoring", running: "Automation running", cooldown: "Cooldown"};
  const stopReasons = ["", "Humidity reached the stop condition", "Maximum runtime reached", "Automation disabled", "Humidity reading unavailable", "Start conditions unmet", "Run timer unavailable"];
  const minute = 60_000;
  const hour = 60 * minute;
  const percent = value => value === null ? "—" : `${value.toFixed(1)}%`;
  let latest;
  let selection;
  let runs = [];
  let segments = [];
  let from;
  let until;
  let clock;
  let preciseClock;
  let optionsKey;

  function duration(milliseconds, detailed = false) {
    const seconds = Math.floor(milliseconds / 1000);
    if (seconds === 0) return "< 1 sec";
    const parts = [];
    if (seconds >= 3600) parts.push(`${Math.floor(seconds / 3600)}h`);
    if (seconds >= 60) parts.push(`${Math.floor(seconds / 60) % 60}m`);
    if (seconds % 60 && (detailed || seconds < 60)) parts.push(`${seconds % 60}s`);
    return parts.join(" ");
  }

  function fanTimeline(points) {
    const history = [];
    if (points[0]?.[0] !== 0) history.push({start: from, end: from + (points[0]?.[0] ?? until - from), state: -1});
    points.forEach(([offset, state], index) => {
      const start = from + offset;
      const next = points[index + 1];
      const end = next ? from + next[0] : until;
      if (end <= start) return;
      history.push({start, end, state, knownStart: points[index - 1]?.[1] === 0, nextState: next?.[1], stopReason: next?.[2]});
    });
    return history;
  }

  function humidityPath(points, x, y) {
    const steps = [];
    let active = false;
    for (const [offset, value] of points) {
      const position = x(from + offset);
      if (active) steps.push(`H${position}`);
      if (value === -1) {
        active = false;
      } else {
        const height = y(value / 100);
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
    const {humidity, baseline, start_limit: startLimit, stop_limit: stopLimit} = latest;
    const left = 44;
    const right = width - 18;
    const x = time => (left + (time - from) / (until - from) * (right - left)).toFixed(2);
    const low = Math.min(humidity.low?.value ?? stopLimit, baseline.low?.value ?? stopLimit, stopLimit);
    const high = Math.max(humidity.high?.value ?? startLimit, baseline.high?.value ?? startLimit, startLimit);
    const step = high - low > 55 ? 20 : 10;
    const bottom = Math.max(0, Math.floor((low - 3) / step) * step);
    const top = Math.min(100, Math.ceil((high + 3) / step) * step);
    const y = value => (9 + (top - value) / (top - bottom) * 116).toFixed(2);
    const ticks = [];
    for (let value = bottom; value <= top; value += step) ticks.push(value);
    const times = width < 410 ? [from, from + 12 * hour, until] : [from, from + 6 * hour, from + 12 * hour, from + 18 * hour, until];

    chart.setAttribute("viewBox", `0 0 ${width} 194`);
    chart.innerHTML = `
      <defs><pattern id="hs-gap" patternUnits="userSpaceOnUse" width="5" height="5" patternTransform="rotate(40)">
        <line class="hs-hatch" x1="0" x2="0" y1="0" y2="5" stroke-width="2"/>
      </pattern></defs>
      ${run ? `<rect class="hs-band" x="${x(run.start)}" y="9" width="${x(run.end) - x(run.start)}" height="136"/>` : ""}
      ${ticks.map(value => `
        <line class="hs-grid" x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}"/>
        <text x="${left - 7}" y="${Number(y(value)) + 4}" text-anchor="end">${value}%</text>`).join("")}
      ${[startLimit, stopLimit].map(value => `<line class="hs-guide" x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}"/>`).join("")}
      <path class="hs-baseline-line" d="${humidityPath(baseline.points, x, y)}"/>
      <path class="hs-humidity-line" d="${humidityPath(humidity.points, x, y)}"/>
      ${humidity.current === null ? "" : `<circle class="hs-latest" cx="${right}" cy="${y(humidity.current)}" r="3"/>`}
      <text x="${left - 7}" y="158" text-anchor="end">Fan on</text>
      <rect class="hs-off" x="${left}" y="149" width="${right - left}" height="12" rx="3"/>
      ${segments.filter(segment => segment.state !== 0).map(segment => {
        const start = Number(x(segment.start));
        const span = Number(x(segment.end)) - start;
        if (segment.state === -1) return `<rect fill="url(#hs-gap)" x="${start}" y="149" width="${span}" height="12"/>`;
        return `<rect class="hs-on" x="${Math.min(start, right - 1)}" y="149" width="${Math.max(1, span)}" height="12">
          <title>${runDescription(segment)}</title></rect>`;
      }).join("")}
      ${times.map(time => {
        const label = time === until ? "Now" : clock.format(time);
        const anchor = time === from ? "start" : time === until ? "end" : "middle";
        return `<line class="hs-grid" x1="${x(time)}" x2="${x(time)}" y1="162" y2="168"/>
          <text x="${x(time)}" y="182" text-anchor="${anchor}">${label}</text>`;
      }).join("")}`;
  }

  function runLabel(run) {
    const end = run.nextState === undefined ? "Now" : clock.format(run.end);
    return `${clock.format(run.start)}–${end}`;
  }

  function runDescription(run) {
    if (!run) return "";
    const start = preciseClock.format(run.start);
    const end = run.nextState === undefined ? "now" : preciseClock.format(run.end);
    const parts = [`${run.knownStart ? "Fan on" : "Observed on"} ${start}–${end}`, duration(run.end - run.start, true)];
    if (run.nextState === -1) parts.push("Fan state became unavailable");
    if (run.nextState === 0) parts.push(run.stopReason ? `App requested off · ${stopReasons[run.stopReason]}` : "Switch reported off");
    return parts.join(" · ");
  }

  function selectedRun() { return runs.find(run => run.start === selection) ?? runs[0]; }

  function renderSelection() {
    const run = selectedRun();
    for (const button of runButtons.children) button.setAttribute("aria-pressed", String(Number(button.value) === run?.start));
    olderRuns.value = runs.slice(3).includes(run) ? String(run.start) : "";
    setText("run-detail", runDescription(run));
    drawChart(run);
  }

  function renderRunControls() {
    const labels = runs.map(runLabel);
    const key = JSON.stringify(runs.map((run, index) => [run.start, labels[index]]));
    if (key !== optionsKey) {
      optionsKey = key;
      const focused = document.activeElement?.parentElement === runButtons ? document.activeElement.value : null;
      runButtons.replaceChildren(...runs.slice(0, 3).map((run, index) => {
        const button = document.createElement("button");
        button.type = "button";
        button.value = run.start;
        button.textContent = `${index === 0 ? "Last run " : ""}${labels[index]}`;
        return button;
      }));
      if (focused !== null) [...runButtons.children].find(button => button.value === focused)?.focus();
      const placeholder = new Option("Choose a run", "");
      placeholder.disabled = true;
      olderRuns.replaceChildren(placeholder, ...runs.slice(3).map((run, index) => new Option(labels[index + 3], run.start)));
      get("older").hidden = runs.length <= 3;
    }
    renderSelection();
  }

  function render(snapshot) {
    latest = snapshot;
    from = Date.parse(snapshot.window_start);
    until = Date.parse(snapshot.as_of);
    const timeZone = snapshot.timezone === "Local" ? undefined : snapshot.timezone;
    clock = new Intl.DateTimeFormat(undefined, {timeZone, hour: "2-digit", minute: "2-digit", hourCycle: "h23"});
    preciseClock = new Intl.DateTimeFormat(undefined, {timeZone, hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23"});
    const {humidity, baseline, fan} = snapshot;
    const currentFan = fan.at(-1)?.[1];
    setText("fan", currentFan === 1 ? "Ventilation on" : currentFan === 0 ? "Ventilation off" : "Ventilation unavailable");
    setText("phase", snapshot.schedule_ready ? phases[snapshot.phase] : "Waiting for schedule");
    setText("now", percent(humidity.current));
    setText("baseline", baseline.current === null ? "Baseline unavailable" : `${percent(baseline.current)} baseline`);
    for (const extreme of ["high", "low"]) {
      const reading = humidity[extreme];
      setText(extreme, percent(reading?.value ?? null));
      setText(`${extreme}-time`, reading ? `at ${clock.format(Date.parse(reading.at))}` : "No reading");
    }
    setText("limits", `Current limits · Start ${snapshot.start_limit}% · Stop ${snapshot.stop_limit}%`);

    segments = fanTimeline(fan);
    runs = segments.filter(segment => segment.state === 1).reverse();
    if (!runs.some(run => run.start === selection)) selection = undefined;
    const total = runs.reduce((elapsed, run) => elapsed + run.end - run.start, 0);
    const hasFanHistory = fan.some(([, state]) => state !== -1);
    setText("run-summary", total > 0 ? `${runs.length} ${runs.length === 1 ? "run" : "runs"} · ${duration(total)} on`
      : hasFanHistory ? "No observed runs" : "No fan observations");
    const fanGap = segments.some(segment => segment.state === -1);
    const humidityGap = [humidity.points, baseline.points].some(points => points[0]?.[0] !== 0 || points.some(([, value]) => value === -1));
    setText("history-coverage", fanGap ? "Partial history · Hatched areas show unknown fan state" : "Partial humidity history");
    get("history-coverage").hidden = !fanGap && !humidityGap;
    const updated = get("updated");
    updated.dateTime = snapshot.as_of;
    setText("updated", `Updated ${preciseClock.format(until)}`);
    updated.hidden = false;
    get("status").hidden = false;
    get("body").hidden = false;
    renderRunControls();
  }

  async function refresh() {
    try {
      const response = await fetch(endpoint, {cache: "no-store", signal: AbortSignal.timeout(8000)});
      if (!response.ok) throw new Error(response.status === 503 ? "Waiting for live readings…" : "Could not load humidity status");
      render(await response.json());
      get("connection").hidden = true;
    } catch (error) {
      setText("connection", latest ? "Live updates paused · Showing last snapshot" : error.message);
      get("connection").hidden = false;
    } finally {
      window.setTimeout(refresh, 5000);
    }
  }

  runButtons.addEventListener("click", event => {
    if (event.target.tagName !== "BUTTON") return;
    selection = Number(event.target.value);
    renderSelection();
  });
  olderRuns.addEventListener("change", () => {
    selection = Number(olderRuns.value);
    renderSelection();
  });
  new ResizeObserver(() => drawChart(selectedRun())).observe(chart);
  refresh();
})();
