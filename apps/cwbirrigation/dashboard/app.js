"use strict";
(() => {
  const get = name => document.getElementById("ir-" + name);
  const id = decodeURIComponent(location.pathname.split("/")[2]);
  const endpoint = "/api/apps/" + encodeURIComponent(id) + "/dashboard-status";
  const numbers = new Intl.NumberFormat(undefined, {maximumFractionDigits: 2});
  const signed = new Intl.NumberFormat(undefined, {maximumFractionDigits: 2, signDisplay: "exceptZero"});
  const dateLabels = new Intl.DateTimeFormat(undefined, {timeZone: "UTC", weekday: "short", day: "numeric"});
  const shortDate = new Intl.DateTimeFormat(undefined, {timeZone: "UTC", month: "short", day: "numeric"});
  const svgNS = "http://www.w3.org/2000/svg";
  let latest;

  function node(tag, text = "", className = "") {
    const element = document.createElement(tag);
    element.textContent = text;
    if (className) element.className = className;
    return element;
  }

  function svgNode(tag, attrs) {
    const element = document.createElementNS(svgNS, tag);
    for (const [key, value] of Object.entries(attrs)) element.setAttribute(key, value);
    return element;
  }

  function duration(minutes = 0) {
    const seconds = Math.round(minutes * 60);
    if (seconds === 0 && minutes > 0) return "< 1 sec";
    if (seconds < 60) return seconds + " sec";
    const remainder = seconds % 60;
    return numbers.format(Math.floor(seconds / 60)) + " min" + (remainder ? " " + remainder + " sec" : "");
  }

  function dailyDate(date) {
    return new Date(date + "T00:00:00Z");
  }

  function planText(plan, snapshot, formatTime, formatDateTime) {
    const when = plan.scheduled_at && formatTime.format(new Date(plan.scheduled_at));
    switch (plan.state) {
      case "expected": return [duration(plan.minutes) + " expected", "Scheduled today at " + when];
      case "starting": return ["Starting irrigation", duration(plan.minutes) + " planned"];
      case "running": return ["Watering now", duration(plan.minutes) + " planned"];
      case "stopping": return ["Closing tap"];
      case "failed": return ["Tap closure unconfirmed"];
      case "completed": return [duration(plan.minutes) + " watered", "Scheduled run completed"];
      case "run_unobserved": return ["Scheduled run ended", "Duration unavailable after an observation gap"];
      case "start_failed": return ["Scheduled start unconfirmed"];
      case "busy": return ["Scheduled run skipped", "Tap was busy at " + when];
      case "passed": return ["Scheduled time passed", "No result in memory for " + when];
      case "below_minimum": return ["No irrigation expected today", "Calculated duration is below the " + duration(snapshot.minimum_run_minutes) + " minimum"];
      case "disabled": return ["Scheduled irrigation disabled"];
      case "tap_disabled": return ["Scheduled watering disabled for this tap"];
      case "unavailable": return ["Plan unavailable", "Waiting for Home Assistant inputs"];
      case "balanced": return ["No irrigation today", "EV queue is balanced"];
      case "surplus": {
        const passed = plan.scheduled_at && new Date(plan.scheduled_at) < new Date(snapshot.as_of);
        const reason = plan.rain ? "Recent rain raised the queue" : passed ? "Water surplus at scheduled start" : "Water surplus";
        if (!plan.resume_at) return ["No irrigation today", reason];
        const resume = new Date(plan.resume_at);
        const days = Math.round((resume - new Date(snapshot.as_of)) / 86400000);
        const hold = days < 1 ? "under a day" : days === 1 ? "~1 day" : "~" + numbers.format(days) + " days";
        return [
          "No irrigation for " + hold + (plan.rain ? " due to rain" : ""),
          "Earliest estimated run " + formatDateTime.format(resume) + " · assumes no more rain",
        ];
      }
      default: return ["No run scheduled today", plan.minutes ? duration(plan.minutes) + " at the current EV queue" : ""];
    }
  }

  function tapRow(tap, snapshot, formatTime, formatDateTime) {
    const row = node("li", "", "ir-tap-grid");
    const queue = node("div", "", "ir-queue");
    const status = tap.queue === null ? "" : tap.queue > 0 ? "Surplus" : tap.queue < 0 ? "Deficit" : "Balanced";
    if (status) queue.classList.add("ir-" + status.toLowerCase());
    queue.append(node("span", "EV queue ", "ir-sr-only"),
      node("strong", tap.queue === null ? "Unavailable" : signed.format(tap.queue)), node("span", status));
    const [main, detail] = planText(tap.today, snapshot, formatTime, formatDateTime);
    const plan = node("div", "", "ir-plan");
    plan.append(node("strong", main));
    if (detail) plan.append(node("p", detail));
    row.append(node("h2", tap.name), queue, plan);
    return row;
  }

  function dateRow(dates) {
    const label = node("div", "", "ir-days");
    label.setAttribute("aria-hidden", "true");
    label.append(...dates.map(date => node("span", dateLabels.format(dailyDate(date)))));
    return [node("div"), label];
  }

  function chartRow(name, detail, values, dates, scale, unit, kind) {
    const row = node("div", "", "ir-week-row ir-" + kind);
    const label = node("header");
    label.append(node("h3", name), node("p", detail));
    const bars = node("ol", "", "ir-bars");
    bars.setAttribute("aria-label", name + " daily " + (kind === "rain" ? "rainfall" : "irrigation"));
    bars.append(...values.map(({value, partial}, index) => {
      const cell = node("li", "", value === null ? "ir-gap" : "");
      const date = shortDate.format(dailyDate(dates[index]));
      const measure = value === null ? "no observation" : numbers.format(value) + " " + unit;
      cell.setAttribute("aria-label", date + ", " + measure + (partial ? ", partial day" : ""));
      cell.title = cell.getAttribute("aria-label");
      if (value > 0) cell.style.setProperty("--height", 100 * (value / scale) + "%");
      cell.append(node("span", value === null ? "–" : numbers.format(value) + (partial ? "∗" : "")));
      return cell;
    }));
    row.append(label, bars);
    return row;
  }

  function trendRow(tap, index, dates, scale) {
    const row = node("div", "", "ir-week-row ir-trend");
    const descriptions = tap.queue_history.map((value, i) => value === null ? null :
      shortDate.format(dailyDate(dates[i])) + " " + signed.format(value)).filter(Boolean);
    const chart = svgNode("svg", {
      viewBox: "0 0 700 100", preserveAspectRatio: "none", role: "img",
      "aria-label": tap.name + " EV queue. " + (descriptions.length ? descriptions.join(", ") : "No observations"),
    });
    const gradientID = "ir-trend-color-" + index;
    const defs = svgNode("defs", {});
    const gradient = svgNode("linearGradient", {id: gradientID, x1: 0, x2: 0, y1: 0, y2: 100, gradientUnits: "userSpaceOnUse"});
    gradient.append(svgNode("stop", {offset: "50%", class: "ir-surplus-stop"}), svgNode("stop", {offset: "50%", class: "ir-deficit-stop"}));
    defs.append(gradient);
    chart.append(defs, svgNode("line", {x1: 0, y1: 50, x2: 700, y2: 50}));
    let points = [];
    function drawPoints() {
      if (points.length > 1) {
        chart.append(svgNode("polyline", {points: points.join(" "), stroke: "url(#" + gradientID + ")"}));
      } else if (points.length === 1) {
        const [cx, cy] = points[0].split(",").map(Number);
        chart.append(svgNode("line", {x1: cx, x2: cx, y1: cy, y2: cy, class: cy > 50 ? "ir-deficit-dot" : "ir-surplus-dot"}));
      }
      points = [];
    }
    tap.queue_history.forEach((value, i) => {
      if (value === null) drawPoints();
      else points.push((50 + i * 100) + "," + (50 - (value / scale) * 44));
    });
    drawPoints();
    row.append(node("h3", tap.name), chart);
    return row;
  }

  function render(snapshot) {
    const {dates, taps, rain, timezone, ev_rate: rate, ev_today: evToday, rate_is_previous_day: previous} = snapshot;
    const clock = new Intl.DateTimeFormat(undefined, {timeZone: timezone, hour: "2-digit", minute: "2-digit"});
    const dateTime = new Intl.DateTimeFormat(undefined, {timeZone: timezone, weekday: "short", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit"});
    get("updated").dateTime = snapshot.as_of;
    get("updated").textContent = "Updated " + dateTime.format(new Date(snapshot.as_of));
    get("updated").hidden = false;
    get("ev-label").textContent = evToday !== null ? "Today’s EV" : previous && rate !== null ? "Last daily EV rate" : "Today’s EV rate";
    get("ev-value").textContent = evToday !== null ? numbers.format(evToday) + " EV so far" :
      rate !== null ? numbers.format(rate) + " EV/day" : "Unavailable";
    get("ev-detail").hidden = !(evToday !== null && rate !== null);
    get("ev-detail").textContent = rate === null ? "" : "Last daily rate · " + numbers.format(rate) + " EV/day";
    get("ev").hidden = false;
    get("taps").replaceChildren(...taps.map(tap => tapRow(tap, snapshot, clock, dateTime)));
    get("range").textContent = shortDate.format(dailyDate(dates[0])) + " – " + shortDate.format(dailyDate(dates.at(-1)));
    get("week-days").replaceChildren(...dateRow(dates));
    get("trend-days").replaceChildren(...dateRow(dates));

    const rainScale = Math.max(1, ...rain.map(sample => sample.value ?? 0));
    const rainTotal = rain.reduce((sum, sample) => sum + (sample.value ?? 0), 0);
    const rainDetail = rain.some(sample => sample.value !== null) ? numbers.format(rainTotal) + " mm recorded" : "No rain observations in memory";
    get("rain").replaceChildren(chartRow("Rain signature", rainDetail, rain, dates, rainScale, "mm", "rain"));
    const waterScale = Math.max(1, ...taps.flatMap(tap => tap.watering.map(sample => sample.value ?? 0)));
    get("watering").replaceChildren(...taps.map(tap => {
      const last = tap.last_run;
      const detail = last ? "Last run " + dateTime.format(new Date(last.started_at)) + " · " + duration(last.minutes) : "No completed run in memory";
      return chartRow(tap.name, detail, tap.watering, dates, waterScale, "min", "watering");
    }));
    const queueScale = Math.max(1, ...taps.flatMap(tap => tap.queue_history.map(value => Math.abs(value ?? 0))));
    get("trends").replaceChildren(...taps.map((tap, i) => trendRow(tap, i, dates, queueScale)));
    get("body").hidden = false;
  }

  async function refresh() {
    const status = get("status");
    try {
      const response = await fetch(endpoint, {cache: "no-store", signal: AbortSignal.timeout(8000)});
      if (!response.ok) throw new Error(response.status === 503 ? "Waiting for Home Assistant" : "Could not load irrigation");
      const snapshot = await response.json();
      render(snapshot);
      latest = snapshot;
      status.hidden = true;
    } catch (error) {
      status.textContent = latest ? "Live updates paused · showing last snapshot" : error.message;
      status.hidden = false;
    } finally {
      window.setTimeout(refresh, 5000);
    }
  }

  refresh();
})();
