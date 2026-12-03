"use strict";
(() => {
  const root = document.getElementById("water-monitor-dashboard");
  const get = name => document.getElementById(`wm-${name}`);
  const period = get("period");
  const more = get("more");
  const id = decodeURIComponent(location.pathname.split("/")[2]);
  const url = `/api/apps/${encodeURIComponent(id)}/dashboard-status`;
  const number = new Intl.NumberFormat();
  const issueTypes = {
    volume: "Burst volume",
    duration: "Sustained flow",
    leak: "Possible leak",
    away: "Unexpected away burst",
    daily: "Daily limit exceeded",
    meter: "Meter decrease",
  };
  const rules = {
    duration: ["Sustained flow", "min", "Starts at the first increase"],
    normal_volume: ["Burst volume", "L", "Outside expected irrigation"],
    irrigation_volume: ["Irrigation burst volume", "L", "Total for a burst that includes irrigation"],
    away_volume: ["Away burst volume", "L", "Usage while away with taps off"],
    leak: ["Possible leak", "bursts", "One-liter bursts during this away period"],
    daily: ["Daily usage", "L", "Checked and reset at sunset"],
  };
  const states = {
    alert_open: "Alert open",
    needs_confirmation: "Awaiting confirming increase",
    paused: "Paused",
    idle: "Idle",
    inactive: "Inactive",
  };
  const channels = {
    home_assistant: "Home Assistant",
    pagefire: "PageFire",
    pagefire_water: "PageFire · volume",
    "pagefire_water-total": "PageFire · duration",
    xiaomi_gateway: "Xiaomi gateway",
  };
  const delivery = {
    queued: "Queued",
    not_queued: "Not queued",
    acknowledged: "Accepted",
    applied: "Accepted",
    already_seen: "Already accepted",
    duplicate_active: "Already open",
    not_active: "Already closed",
    failed: "Failed",
    cancelled: "Cancelled",
    unknown: "Unconfirmed",
  };
  let latest;
  let timezone;
  let clock;
  let dateTime;
  let lastNoticeKey;

  function node(tag, text = "", className = "") {
    const element = document.createElement(tag);
    if (text) element.textContent = text;
    if (className) element.className = className;
    return element;
  }

  function setText(el, text) {
    if (el.textContent !== text) el.textContent = text;
  }

  function updateTime(value) {
    if (value === timezone) return;
    timezone = value;
    clock = new Intl.DateTimeFormat(undefined, {timeZone: timezone, hour: "2-digit", minute: "2-digit"});
    dateTime = new Intl.DateTimeFormat(undefined, {timeZone: timezone, dateStyle: "medium", timeStyle: "short"});
  }

  function timeNode(value, formatter = dateTime) {
    const el = node("time", formatter.format(new Date(value)));
    el.dateTime = value;
    return el;
  }

  function renderStatus(snapshot) {
    const {meter, meter_state: meterState, last_reading_at: lastReading, burst_started_at: started,
      burst_liters: liters, presence, irrigation} = snapshot;
    const meterLabels = {
      reporting: "Reporting",
      awaiting_quiet: "Checking for quiet",
      unavailable: "Unavailable",
    };
    const homeLabels = {home: "Home", not_home: "Away", unknown: "Unknown", unavailable: "Unknown"};
    const tapLabels = {allowance: "Irrigation allowance active", off: "Irrigation off", unknown: "Irrigation unknown"};
    setText(get("meter"), meterLabels[meterState]);
    get("meter").toggleAttribute("data-offline", meterState !== "reporting");
    const reading = lastReading ? clock.format(new Date(lastReading)) : "";
    setText(get("freshness"), reading ? `${meter} · Last reading ${reading}` : meter);
    setText(get("burst"), liters === null ? "No active burst" : `${number.format(liters)} L total`);
    setText(get("started"), started ? `Started ${clock.format(new Date(started))}` : "Waiting for a meter increase");
    setText(get("home"), Object.hasOwn(homeLabels, presence) ? homeLabels[presence] : "Other location");
    setText(get("taps"), tapLabels[irrigation]);
  }

  function renderOpen(snapshot) {
    const list = get("open");
    const count = get("open-count");
    const previous = list.dataset.issueKey;
    const key = JSON.stringify([timezone, snapshot.open_issues.map(({at, kind, rule, message}) => [at, kind, rule, message])]);
    setText(count, String(snapshot.open_issues.length));
    count.toggleAttribute("data-open", snapshot.open_issues.length > 0);
    if (previous === key) return;
    list.dataset.issueKey = key;
    if (!snapshot.open_issues.length) {
      const empty = node("li", "", "wm-empty");
      empty.append(node("strong", "No open issues"));
      list.replaceChildren(empty);
      return;
    }
    list.replaceChildren(...snapshot.open_issues.map(({at, kind, rule, message}) => {
      const item = node("li");
      const title = rule === "irrigation_volume" || rule === "away_volume" ? rules[rule][0] : issueTypes[kind];
      const time = node("span", "Open since ");
      time.append(timeNode(at, clock));
      item.append(node("strong", title), time, node("p", message));
      return item;
    }));
  }

  function metricValue(value, unit, isLimit) {
    if (value === null) return "—";
    if (unit !== "min") return number.format(value);
    const minutes = Math.floor(value / 60);
    const seconds = value % 60;
    return isLimit || !seconds ? number.format(minutes) : `${number.format(minutes)}:${String(seconds).padStart(2, "0")}`;
  }

  function metric(key, snapshot) {
    const [label, unit, defaultHint] = rules[key];
    const {value, limit, state} = snapshot.progress[key];
    const ratio = value === null ? 0 : Math.floor(100 * value / limit);
    const capped = Math.min(ratio, 100);
    const tone = state === "alert_open" || ratio >= 100 ? "over" : ratio >= 75 ? "near" : "";
    const status = states[state] || (ratio > 100 ? "Above limit" : ratio === 100 ? "At limit" : ratio >= 75 ? "Near limit" : "Below limit");
    const displayValue = metricValue(value, unit, false);
    const displayLimit = `${metricValue(limit, unit, true)} ${unit}`;
    const row = node("article", "", "wm-metric");
    row.dataset.tone = tone;
    const durationPaused = key === "duration" && value !== null &&
      (snapshot.meter_state !== "reporting" || !snapshot.flow_started_at);
    row.toggleAttribute("data-paused", state === "paused" || durationPaused || snapshot.meter_state === "unavailable");
    const top = node("div", "", "wm-metric-label");
    const readout = node("div", "", "wm-readout");
    readout.append(node("strong", displayValue), ` / ${displayLimit}`);
    if (value !== null) readout.append(node("span", `${ratio}%`, "wm-percent"));
    top.append(node("h3", label), readout);
    const track = node("div", "", "wm-bar");
    const fill = node("div", "", "wm-fill");
    fill.style.setProperty("--wm-progress", `${capped}%`);
    track.append(fill);
    if (value === null) {
      track.setAttribute("aria-hidden", "true");
    } else {
      track.setAttribute("role", "progressbar");
      track.setAttribute("aria-label", label);
      track.setAttribute("aria-valuenow", capped);
      track.setAttribute("aria-valuemin", "0");
      track.setAttribute("aria-valuemax", "100");
      track.setAttribute("aria-valuetext", `${displayValue} of ${displayLimit}, ${ratio}%, ${status}`);
    }
    let hint = defaultHint;
    if (key === "duration" && value !== null) {
      hint = durationPaused ? "Last confirmed duration" : `Continuous since ${clock.format(new Date(snapshot.flow_started_at))}`;
    }
    const detail = node("div", "", "wm-metric-detail");
    detail.append(node("span", hint), node("span", status, "wm-metric-state"));
    row.append(top, track, detail);
    return row;
  }

  function renderCounts() {
    if (!latest) return;
    const totals = period.value === "1" ? latest.counts_today : latest.counts_last_seven_days;
    get("counts").replaceChildren(...Object.entries(issueTypes).map(([kind, label]) => {
      const row = node("tr");
      const header = node("th", label);
      header.scope = "row";
      row.append(header, node("td", number.format(totals[kind] ?? 0)));
      return row;
    }));
    const historyZone = latest.history_timezone === timezone ? "" : ` · Counts use ${latest.history_timezone}`;
    const gap = latest.history_gap_end ? ` · Observation gap before ${dateTime.format(new Date(latest.history_gap_end))}` : "";
    setText(get("history-since"), `Observed since ${dateTime.format(new Date(latest.history_since))}${historyZone}${gap}`);
  }

  function renderNotices() {
    const options = latest.notifications;
    const list = get("notices");
    const expanded = more.getAttribute("aria-expanded") === "true" && options.length > 3;
    const key = JSON.stringify([timezone, expanded, options]);
    if (key === lastNoticeKey) return;
    lastNoticeKey = key;
    if (!expanded) more.setAttribute("aria-expanded", "false");
    more.hidden = options.length <= 3;
    more.textContent = expanded ? "Show fewer notifications" : "Show older notifications";
    list.toggleAttribute("data-expanded", expanded);
    if (!options.length) {
      list.replaceChildren(node("li", "No notifications recorded", "wm-detail"));
      return;
    }
    const scroll = list.scrollTop;
    list.replaceChildren(...options.slice(0, expanded ? options.length : 3).map(({at, message, channels: attempts}) => {
      const item = node("li");
      const meta = node("div", "", "wm-notice-meta");
      const deliveryList = node("div");
      for (const [channel, label] of Object.entries(channels)) {
        const status = attempts?.[channel];
        if (!status) continue;
        const badge = node("span", `${label} · ${delivery[status] || "Unconfirmed"}`, "wm-channel");
        badge.toggleAttribute("data-problem", ["failed", "not_queued", "cancelled", "unknown"].includes(status));
        deliveryList.append(badge);
      }
      meta.append(deliveryList, timeNode(at));
      item.append(node("strong", message, "wm-notice-text"), meta);
      return item;
    }));
    if (expanded) list.scrollTop = scroll;
  }

  function render(snapshot) {
    updateTime(snapshot.timezone);
    renderStatus(snapshot);
    renderOpen(snapshot);
    get("metrics").replaceChildren(...Object.keys(rules).map(key => metric(key, snapshot)));
    renderCounts();
    renderNotices();
    const updated = get("updated");
    updated.dateTime = snapshot.as_of;
    setText(updated, `Updated ${clock.format(new Date(snapshot.as_of))}`);
    updated.hidden = false;
    get("body").hidden = false;
  }

  async function refresh() {
    const connection = get("connection");
    try {
      const response = await fetch(url, {cache: "no-store", signal: AbortSignal.timeout(8000)});
      if (!response.ok) throw new Error(response.status === 503 ? "Waiting for the water monitor" : "Could not load the water monitor");
      const snapshot = await response.json();
      latest = snapshot;
      render(snapshot);
      root.removeAttribute("data-stale");
      setText(connection, "");
      connection.hidden = true;
    } catch (error) {
      root.toggleAttribute("data-stale", Boolean(latest));
      setText(connection, latest ? "Live updates paused · showing last snapshot" : error.message);
      connection.hidden = false;
    } finally {
      window.setTimeout(refresh, 2000);
    }
  }

  period.addEventListener("change", renderCounts);
  more.addEventListener("click", () => {
    more.setAttribute("aria-expanded", String(more.getAttribute("aria-expanded") !== "true"));
    renderNotices();
  });
  refresh();
})();
