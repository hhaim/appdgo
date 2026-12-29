"use strict";

(() => {
  const instance = decodeURIComponent(location.pathname.split("/")[2]);
  const endpoint = `/api/apps/${encodeURIComponent(instance)}/dashboard-status`;
  const get = name => document.getElementById(`boiler-24h-${name}`);
  const chart = get("chart");
  const scrub = get("scrub");
  const day = 24 * 60 * 60;
  const maximumGap = 150;
  const minimumRun = 5 * 60;
  const powerOff = 1, powerOn = 2;
  let status, points = [], rises = [], rates = [], boostSpans = [], powerSpans = [];
  let clock, shortClock, dateTime, selectedTime = null;
  let x, y, left, plotWidth, cursor, cursorPoint;

  const finite = value => Number.isFinite(value);
  const temperature = value => finite(value) ? `${value.toFixed(1)} °C` : "—";
  const rateLabel = run => `${(run.rise * 3600 / (run.end - run.start)).toFixed(1)} °C/h`;
  const clamp = (value, min, max) => Math.max(min, Math.min(max, value));
  const text = (name, value) => { if (get(name).textContent !== value) get(name).textContent = value; };
  const duration = seconds => {
    if (seconds < 60) return "< 1 min";
    const minutes = Math.floor(seconds / 60);
    const hours = Math.floor(minutes / 60);
    return [hours ? `${hours} h` : "", minutes % 60 ? `${minutes % 60} min` : ""].filter(Boolean).join(" ");
  };
  const epoch = offset => new Date((status.window_start + offset) * 1000);
  const sourceAt = point => point.power === powerOn ? "electric" : point.solar ? "solar" : "";
  const boostTarget = point => {
    const target = point.high + status.boost_rise;
    return point.boost && finite(point.high) && target < status.watchdog_max ? target : null;
  };

  function spansFor(property, known) {
    const spans = [];
    points.forEach((point, index) => {
      const value = point[property];
      if (!known(value)) return;
      const end = Math.min(points[index + 1]?.at ?? day, point.at + maximumGap, day);
      if (end <= point.at) return;
      const last = spans.at(-1);
      if (last?.value === value && last.end === point.at) last.end = end;
      else spans.push({ start: point.at, end, value });
    });
    return spans;
  }

  function heatingRuns() {
    const segments = [], runs = [];
    let run = null;
    points.slice(1).forEach((to, index) => {
      const from = points[index];
      const source = sourceAt(from);
      const change = to.tank - from.tank;
      const elapsed = to.at - from.at;
      if (!source || !finite(from.tank) || !finite(to.tank) || elapsed > maximumGap || change < -0.6) {
        run = null;
        return;
      }
      if (change > 0) segments.push({ from, to, source });
      if (run?.source !== source || run.end !== from.at) {
        run = { source, start: from.at, end: to.at, initial: from.tank, rise: change };
        runs.push(run);
        return;
      }
      run.end = to.at;
      run.rise = to.tank - run.initial;
    });
    return [segments, runs.filter(run => run.end - run.start >= minimumRun && run.rise >= 0.1)];
  }

  function pointAt(offset) {
    const next = points.findIndex(point => point.at > offset);
    const before = next === -1 ? points.at(-1) : points[next - 1];
    if (!before || offset - before.at > maximumGap) return {};
    const after = points[next];
    if (!after || after.at - before.at > maximumGap || !finite(before.tank) || !finite(after.tank)) return before;
    const tank = before.tank + (after.tank - before.tank) * (offset - before.at) / (after.at - before.at);
    return { ...before, tank };
  }

  function updateCursor(offset) {
    if (!status || !cursor) return;
    const point = pointAt(offset);
    const sourceAtSelection = sourceAt(point);
    const run = rates.find(run => offset >= run.start && (offset < run.end ||
      run.end === points.at(-1)?.at && offset - run.end <= maximumGap && run.source === sourceAtSelection));
    const source = run?.source ?? sourceAtSelection;
    const label = clock.format(epoch(offset));
    const power = point.power === powerOn ? "ON" : point.power === powerOff ? "OFF" : "—";
    const boost = point.boost === true ? "Active" : point.boost === false ? "Inactive" : "—";
    const position = x(offset);
    cursor.setAttribute("x1", position);
    cursor.setAttribute("x2", position);
    cursorPoint.style.display = finite(point.tank) ? "" : "none";
    if (finite(point.tank)) {
      cursorPoint.setAttribute("cx", position);
      cursorPoint.setAttribute("cy", y(point.tank));
    }
    text("time", label);
    text("temp", temperature(point.tank));
    text("power", power);
    text("boost", boost);
    text("source", source === "electric" ? "Electric ON" : source === "solar" ? "Likely solar" : "—");
    text("rate", run ? rateLabel(run) : "—");
    text("rate-detail", run ? `+${run.rise.toFixed(1)} °C over ${duration(run.end - run.start)}` : "");
    get("power").dataset.reading = power === "ON" ? "electric" : "";
    get("boost").dataset.reading = boost === "Active" ? "boost" : "";
    get("source").dataset.reading = source;
    get("rate").dataset.reading = run?.source ?? "";
  }

  function pathFor(value, step = false) {
    let previous;
    return points.map(point => {
      const reading = value(point);
      if (!finite(reading)) {
        previous = undefined;
        return "";
      }
      const separated = !previous || point.at - previous.at > maximumGap;
      const path = separated ? `M${x(point.at)},${y(reading)}` : step ?
        `H${x(point.at)}V${y(reading)}` : `L${x(point.at)},${y(reading)}`;
      previous = point;
      return path;
    }).join("");
  }

  function rateNotes(top, bottom, right) {
    const used = [];
    return [...rates].sort((a, b) => (b.end - b.start) - (a.end - a.start)).slice(0, 12).map(run => {
      const time = (run.start + run.end) / 2;
      const px = x(time), py = y(pointAt(time).tank);
      if (!finite(py)) return "";
      const label = rateLabel(run);
      const width = label.length * 6.7;
      const placements = [
        { x: px - 9 - width, y: py - 12 },
        { x: px + 9, y: py + 22 },
        { x: px - 9 - width, y: py + 22 },
      ];
      const labelBox = placements.find(box => box.x >= left && box.x + width <= right && box.y >= top + 8 && box.y < bottom &&
        !used.some(other => box.x < other.x + other.width + 5 && box.x + width + 5 > other.x && Math.abs(other.y - box.y) < 14));
      if (!labelBox) return "";
      used.push({ ...labelBox, width });
      const edgeX = labelBox.x > px ? labelBox.x - 2 : labelBox.x + width + 2;
      return `<line class="rate-leader ${run.source}" x1="${px}" x2="${edgeX}" y1="${py}" y2="${labelBox.y - 5}"/>
        <text class="rate-label ${run.source}" x="${labelBox.x}" y="${labelBox.y}">${label}</text>`;
    }).join("");
  }

  function selectedOffset() {
    return selectedTime === null ? day : clamp(selectedTime - status.window_start, 0, day);
  }

  function draw() {
    if (!status) return;
    const width = Math.round(chart.getBoundingClientRect().width);
    if (width <= 0) return;
    left = width < 440 ? 56 : 68;
    const right = width - 10;
    plotWidth = right - left;
    const top = 23, bottom = 205, trackBottom = 263;
    x = time => left + time / day * plotWidth;
    const values = points.flatMap(point => [point.tank, point.low, point.high, boostTarget(point)]).filter(finite);
    const minimum = values.length ? Math.min(...values) : 35;
    const maximum = values.length ? Math.max(...values) : 80;
    const step = Math.max(5, Math.ceil((maximum - minimum) / 25) * 5);
    const lo = Math.floor((minimum - 2) / step) * step;
    const hi = Math.ceil((maximum + 2) / step) * step;
    y = value => bottom - (value - lo) / (hi - lo) * (bottom - top);
    chart.setAttribute("viewBox", `0 0 ${width} 300`);
    const tickCount = width < 440 ? 4 : 6;
    const ticks = Array.from({ length: tickCount + 1 }, (_, index) => day * index / tickCount);
    const yTicks = Array.from({ length: (hi - lo) / step + 1 }, (_, index) => lo + index * step);
    const track = (label, at, spans, active, fill) => `
      <text x="${left - 8}" y="${at + 10}" text-anchor="end">${label}</text>
      <rect x="${left}" y="${at}" width="${plotWidth}" height="13" rx="3" fill="url(#boiler-no-data)"/>
      ${spans.map(span => `<rect class="${span.value === active ? fill : "idle-fill"}" x="${x(span.start)}" y="${at}" width="${x(span.end) - x(span.start)}" height="13"/>`).join("")}`;
    chart.innerHTML = `
      <title id="boiler-chart-title">Boiler history over 24 hours</title>
      <desc id="boiler-chart-desc">Tank temperature, high and low settings, heating rates, and aligned timelines for boiler power and Shabbat boost. Use Inspect time to read individual values.</desc>
      <defs><pattern id="boiler-no-data" width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(40)">
        <rect class="gap-background" width="5" height="5"/><path class="gap-stroke" d="M0 0V5"/></pattern></defs>
      ${boostSpans.filter(span => span.value).map(span => `<rect class="wash" x="${x(span.start)}" y="${top}" width="${x(span.end) - x(span.start)}" height="${trackBottom - top}"/>`).join("")}
      ${ticks.map(at => `<line class="grid" x1="${x(at)}" x2="${x(at)}" y1="${top}" y2="${trackBottom}"/>`).join("")}
      ${yTicks.map(value => `<line class="grid" x1="${left}" x2="${right}" y1="${y(value)}" y2="${y(value)}"/>
        <text x="${left - 8}" y="${y(value) + 4}" text-anchor="end">${value}°</text>`).join("")}
      <g fill="none" stroke-linecap="round" stroke-linejoin="round">
        <path class="high-rule" d="${pathFor(point => point.high, true)}"/>
        <path class="low-rule" d="${pathFor(point => point.low, true)}"/>
        <path class="target-rule" d="${pathFor(boostTarget, true)}"/>
        <path class="tank-path" d="${pathFor(point => point.tank)}"/>
        ${rises.map(({ from, to, source }) => `<path class="${source}-path" d="M${x(from.at)},${y(from.tank)}L${x(to.at)},${y(to.tank)}"/>`).join("")}
      </g>
      ${rateNotes(top, bottom, right)}
      ${points.some(point => finite(point.tank)) ? "" : `<text class="empty" x="${(left + right) / 2}" y="${(top + bottom) / 2}" text-anchor="middle">Waiting for temperature history</text>`}
      ${track("Boiler ON", 224, powerSpans, powerOn, "power-fill")}
      ${track("Boost", 246, boostSpans, true, "boost-fill")}
      ${ticks.map(at => `<text x="${x(at)}" y="285" text-anchor="${at === 0 ? "start" : at === day ? "end" : "middle"}">${at === day ? "Now" : shortClock.format(epoch(at))}</text>`).join("")}
      <line class="cursor" x1="0" x2="0" y1="${top}" y2="${trackBottom}"/>
      <circle class="cursor-point" cx="0" cy="0" r="4"/>`;
    cursor = chart.querySelector(".cursor");
    cursorPoint = chart.querySelector(".cursor-point");
    const offset = selectedOffset();
    scrub.value = offset;
    updateCursor(offset);
  }

  function select(offset) {
    if (!status || !finite(offset)) return;
    selectedTime = offset >= day ? null : status.window_start + offset;
    const value = selectedOffset();
    scrub.value = value;
    scrub.setAttribute("aria-valuetext", clock.format(epoch(value)));
    updateCursor(value);
  }

  function pointerOffset(event) {
    return Math.round(clamp((event.clientX - chart.getBoundingClientRect().left - left) / plotWidth, 0, 1) * day);
  }

  function load(data) {
    status = data;
    const time = { hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone: status.timezone };
    clock = new Intl.DateTimeFormat(undefined, { weekday: "short", ...time });
    shortClock = new Intl.DateTimeFormat(undefined, time);
    dateTime = new Intl.DateTimeFormat(undefined, { weekday: "short", month: "short", day: "numeric", ...time });
    points = status.samples.map(([at, tank, low, high, power, boost, solar]) => ({ at, tank, low, high, power, boost, solar }));
    [rises, rates] = heatingRuns();
    boostSpans = spansFor("boost", value => value !== null);
    powerSpans = spansFor("power", value => value === powerOn || value === powerOff);
    text("period", `Last 24 hours · ${dateTime.formatRange(epoch(0), epoch(day))}`);
    const live = status.boost_active;
    text("live", live === true ? "Boost active" : live === false ? "Boost inactive" : "Boost unavailable");
    get("live").dataset.active = String(live === true);
    const lastBoost = boostSpans.findLast(span => span.value);
    get("boost-span").hidden = !lastBoost;
    if (lastBoost) text("boost-span", `Boost ${shortClock.format(epoch(lastBoost.start))}–${shortClock.format(epoch(lastBoost.end))} · ${duration(lastBoost.end - lastBoost.start)}`);
    draw();
    scrub.setAttribute("aria-valuetext", clock.format(epoch(selectedOffset())));
  }

  async function refresh() {
    try {
      const response = await fetch(endpoint, { cache: "no-store", signal: AbortSignal.timeout(5000) });
      if (!response.ok) throw new Error("Boiler status unavailable");
      load(await response.json());
      scrub.disabled = false;
    } catch {
      text("live", status ? "Offline · Last received history" : "Boiler status unavailable");
      get("live").dataset.active = "false";
    } finally {
      setTimeout(refresh, 15000);
    }
  }

  scrub.addEventListener("input", () => select(scrub.valueAsNumber));
  chart.addEventListener("pointermove", event => { if (event.pointerType === "mouse") updateCursor(pointerOffset(event)); });
  chart.addEventListener("pointerleave", () => { if (status) updateCursor(selectedOffset()); });
  chart.addEventListener("click", event => select(pointerOffset(event)));
  new ResizeObserver(draw).observe(chart);
  scrub.disabled = true;
  refresh();
})();
