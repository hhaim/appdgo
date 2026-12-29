"use strict";
(() => {
  const get = id => document.getElementById(id);
  const range = get("alarm-range");
  const issueViewport = get("alarm-issue-table");
  const issueRows = get("alarm-issue-rows");
  const issueTable = issueRows.closest("table");
  let renderedIssues;
  const day = 24 * 3600;

  function element(tag, text, className) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    if (className) node.className = className;
    return node;
  }

  function badge(id, icon, label) {
    const node = get(id);
    const mark = element("span");
    mark.dataset.icon = "";
    mark.innerHTML = AppDGoIcons.svg(icon);
    node.replaceChildren(mark, label);
  }

  function clockSeconds(clock) {
    const [hours, minutes, seconds = 0] = clock.split(":").map(Number);
    return hours * 3600 + minutes * 60 + seconds;
  }

  function clockLabel(time) {
    const seconds = Math.floor((time + day) % day);
    const hour = Math.floor(seconds / 3600);
    const minute = Math.floor(seconds / 60) % 60;
    const second = seconds % 60;
    const parts = second ? [hour, minute, second] : [hour, minute];
    const label = parts.map(part => String(part).padStart(2, "0")).join(":");
    return time < 0 ? `${label} yesterday` : label;
  }

  const modeLabels = { Armed_day: "Armed Day", Armed_night: "Armed Night", Disarmed: "Disarmed", Masked: "Masked", "no data": "No data" };
  const modeStyles = { Armed_day: "armed-day", Armed_night: "armed-night", Disarmed: "off", Masked: "masked" };
  const zoneLabels = { on: "On", off: "Off", unavailable: "Unavailable", "no data": "No data" };
  const zoneStyles = { on: "on", off: "off" };
  const presenceLabels = { home: "Home", away: "Away", "no data": "No data" };
  const presenceStyles = { home: "home", away: "off" };
  const policyNames = { Armed_day: "Day", Armed_night: "Night" };
  const policyTracks = [{ key: "day", name: "Day" }, { key: "night", name: "Night" }];

  function renderTrack(track, name, changes, now, width, labels, styles) {
    const cutoff = now - width;
    let start = cutoff;
    let state = "no data";
    let reason = "";
    const marks = [];
    const descriptions = [];
    function addMark(end) {
      const mark = element("span", "", `alarm-mark alarm-${styles[state] || "unavailable"}`);
      const description = `${labels[state]} from ${clockLabel(start)} to ${end === now ? "now" : clockLabel(end)}${reason ? ` · ${reason}` : ""}`;
      mark.style.setProperty("--from", `${100 * (start - cutoff) / width}%`);
      mark.style.setProperty("--span", `${100 * (end - start) / width}%`);
      mark.title = description;
      if (end === now && now - start < 10 && (labels === modeLabels || state !== "off")) mark.classList.add("alarm-now");
      marks.push(mark);
      descriptions.push(description);
    }
    for (const [clock, nextState, age, nextReason] of changes) {
      const seconds = clockSeconds(clock);
      const at = age === undefined ? (seconds > now ? seconds - day : seconds) : now - age;
      if (at > start) {
        addMark(at);
        start = at;
      }
      state = nextState;
      reason = nextReason;
    }
    addMark(now);
    track.replaceChildren(...marks);
    track.setAttribute("aria-label", `${name}. ${descriptions.join("; ")}.`);
    return state;
  }

  function zoneLabel(zone) {
    const names = zone.sensors || [];
    const heading = element(names.length ? "summary" : "span", "", "alarm-zone-name");
    heading.append(element("code", zone.id), ` ${zone.name}`);
    if (!names.length) return heading;
    const details = element("details", "", "alarm-zone-help");
    const list = element("ul");
    heading.title = names.join(", ");
    list.append(...names.map(name => element("li", name)));
    details.append(heading, list);
    return details;
  }

  const zoneRows = new Map();
  function renderTimelines(snapshot) {
    const now = clockSeconds(snapshot.as_of);
    const minutes = Number(range.value) * 60;
    const width = minutes * 60;
    get("alarm-axis").replaceChildren(...[1, 0.75, 0.5, 0.25, 0].map((fraction, index) => {
      const elapsed = minutes * fraction;
      const text = elapsed === 0 ? "Now" : elapsed % 60 ? `−${elapsed}m` : `−${elapsed / 60}h`;
      return element("span", text, index % 2 ? "alarm-minor-tick" : "");
    }));

    get("alarm-legacy-history").hidden = Boolean(snapshot.parallel_overnight);
    get("alarm-parallel-history").hidden = !snapshot.parallel_overnight;
    if (snapshot.parallel_overnight) {
      for (const { key, name } of policyTracks) {
        const mode = renderTrack(get(`alarm-${key}-track`), name, snapshot[`${key}_history`] || [], now, width, modeLabels, modeStyles);
        get(`alarm-${key}-history-state`).textContent = policyNames[mode] ? "Armed" : modeLabels[mode];
      }
    } else {
      const mode = renderTrack(get("alarm-mode-track"), "Alarm state", snapshot.mode_history || [], now, width, modeLabels, modeStyles);
      get("alarm-history-state").textContent = modeLabels[mode];
    }
    get("alarm-presence-history").hidden = !snapshot.presence_history;
    if (snapshot.presence_history) {
      const presence = renderTrack(get("alarm-presence-track"), "Household presence", snapshot.presence_history, now, width, presenceLabels, presenceStyles);
      get("alarm-presence-state").textContent = presenceLabels[presence];
    }

    const container = get("alarm-zones");
    const rows = snapshot.zones.map(zone => {
      const key = JSON.stringify([zone.name, zone.sensors]);
      let view = zoneRows.get(zone.id);
      if (view?.key !== key) {
        const row = element("div");
        const track = element("div", "", "alarm-track");
        const heading = element("div", "", "alarm-zone-heading");
        const state = element("span", "", "alarm-zone-state");
        track.setAttribute("role", "img");
        heading.append(zoneLabel(zone), state);
        row.append(heading, track);
        view = { key, row, track, state };
        zoneRows.set(zone.id, view);
      }
      const state = renderTrack(view.track, zone.name, zone.changes, now, width, zoneLabels, zoneStyles);
      view.state.textContent = zoneLabels[state];
      view.state.toggleAttribute("data-on", state === "on");
      return view.row;
    });
    if (container.children.length !== rows.length || rows.some((row, i) => row !== container.children[i])) {
      container.replaceChildren(...rows);
    }
  }

  function fitIssueTable() {
    if (issueRows.children.length <= 3) {
      issueViewport.style.maxHeight = "";
      return;
    }
    const lastVisible = issueRows.children[2].getBoundingClientRect();
    const headerTop = issueTable.getBoundingClientRect().top;
    const horizontalScrollbar = issueViewport.offsetHeight - issueViewport.clientHeight;
    issueViewport.style.maxHeight = `${lastVisible.bottom - headerTop + horizontalScrollbar}px`;
  }

  new ResizeObserver(fitIssueTable).observe(issueTable);

  function renderIssue(rows) {
    const snapshot = JSON.stringify(rows);
    if (renderedIssues === snapshot) return;
    renderedIssues = snapshot;
    const scrollTop = issueViewport.scrollTop;
    get("alarm-issue-empty").hidden = rows.length > 0;
    issueViewport.hidden = rows.length === 0;
    const multipleDays = rows.length > 1 && rows[0].at.slice(0, 10) !== rows[rows.length - 1].at.slice(0, 10);
    issueRows.replaceChildren(...rows.map(item => {
      const row = element("tr");
      const time = element("time", multipleDays ? item.at.slice(0, 19).replace("T", " ") : item.at.slice(11, 19));
      time.dateTime = item.at;
      time.title = item.at;
      const clock = element("td");
      clock.append(time);
      const policy = policyNames[item.policy];
      const action = item.level ? `L${item.level}` : policyNames[item.mode] && policy ? "Armed" : modeLabels[item.mode];
      const label = policy ? `${policy} · ${action}` : action;
      const person = item.person && (item.mode === "Disarmed" ? `${item.person} came home` : `${item.person} was last to leave`);
      row.append(clock, element("td", label), element("td", item.zone), element("td", item.sensor),
        element("td", [person, item.reason].filter(Boolean).join(" · ")));
      return row;
    }));
    fitIssueTable();
    issueViewport.scrollTop = scrollTop;
  }

  function renderCurrent(snapshot) {
    get("snapshot-label").textContent = snapshot.live ? `Updated ${snapshot.as_of}` : `Mock alarm · Sample snapshot ${snapshot.as_of}`;
    const masked = snapshot.mode === "Masked";
    get("alarm-mode").hidden = Boolean(snapshot.parallel_overnight);
    get("alarm-period").hidden = Boolean(snapshot.parallel_overnight);
    for (const { key, name } of policyTracks) {
      get(`alarm-${key}-mode`).hidden = !snapshot.parallel_overnight;
      const armed = snapshot[`${key}_armed`];
      badge(`alarm-${key}-mode`, armed ? "lock" : "unlock", `${name} · ${armed ? "Armed" : masked ? "Masked" : "Disarmed"}`);
    }
    badge("alarm-mode", snapshot.armed ? "lock" : "unlock", snapshot.armed ? "Armed" : masked ? "Disarmed · Masked" : "Disarmed");
    const period = snapshot.mode === "Armed_day" ? "Day" : snapshot.mode === "Armed_night" ? "Night" : snapshot.period;
    const label = snapshot.live ? period : [snapshot.mode, period].filter(Boolean).join(" · ");
    badge("alarm-period", period === "Night" ? "moon" : "sun", label);
    renderHomeNow(snapshot.presence);
    const status = get("alarm-status-detail");
    status.textContent = snapshot.last_error ? `Last error · ${snapshot.last_error}` :
      snapshot.shabbat_paused ? "Automatic alarm paused by the calendar" :
      snapshot.phase === "waiting_for_inputs" ? "Waiting for alarm inputs or output confirmation" : "";
    status.hidden = !status.textContent;
    get("alarm-step").textContent = snapshot.step?.id || "";
    get("alarm-step").hidden = !snapshot.step;
    get("alarm-step-name").textContent = snapshot.step?.label || "No active policy step";
    const levels = get("alarm-levels");
    levels.toggleAttribute("data-live", Boolean(snapshot.live));
    levels.replaceChildren(...Array.from({ length: snapshot.live ? 4 : 6 }, (_, i) => {
      const level = element("li", `L${i}`);
      if (i === snapshot.level) level.setAttribute("aria-current", "true");
      return level;
    }));
    get("alarm-deadline").hidden = !snapshot.deadline;
    if (snapshot.deadline) {
      const { label, time, remaining_seconds } = snapshot.deadline;
      get("deadline-icon").innerHTML = AppDGoIcons.svg("clock");
      const owner = snapshot.parallel_overnight && policyNames[snapshot.alert_policy];
      get("deadline-label").textContent = `${owner ? `${owner} · ` : ""}${label} ${time}`;
      get("deadline-remaining").textContent = `${remaining_seconds}s left`;
    }

    get("alarm-current-legacy").hidden = Boolean(snapshot.parallel_overnight);
    get("alarm-current-policies").hidden = !snapshot.parallel_overnight;
    if (snapshot.parallel_overnight) {
      for (const { key } of policyTracks) {
        renderDecision(get(`${key}-trigger`), get(`${key}-decision`), snapshot.policies[key], snapshot.zones);
      }
    } else {
      renderDecision(get("current-trigger"), get("current-decision"), snapshot, snapshot.zones);
    }
    get("alarm-content").hidden = false;
  }

  function renderHomeNow(presence) {
    get("alarm-home-now").hidden = !presence;
    if (!presence) return;
    const people = presence.people || [];
    const initials = get("alarm-home-initials");
    const names = people.map(person => person.name).join(", ");
    initials.textContent = people.length ? people.map(person => person.initial).join(" · ") : presenceLabels[presence.state];
    initials.title = names;
    get("alarm-home-names").textContent = names || (presence.state === "home" ? "Person unconfirmed" : presenceLabels[presence.state]);
  }

  function renderDecision(path, decision, policy, zones) {
    if (policy.trigger.length) {
      const root = element("ol", "", "alarm-path");
      let parent = root;
      policy.trigger.forEach(({ zone, time }, i) => {
        const item = element("li");
        const name = zones.find(entry => entry.id === zone)?.name;
        item.append(element("time", time, "alarm-subtle"), element("code", zone), name ? ` ${name}` : "");
        parent.append(item);
        if (i < policy.trigger.length - 1) {
          parent = element("ol");
          item.append(parent);
        }
      });
      path.replaceChildren(root);
    } else {
      path.textContent = "No active trigger";
    }
    if (policy.active_paths?.length) {
      const routes = element("ul");
      for (const { steps, matched_steps } of policy.active_paths) {
        const labels = steps.map(zones => zones.length === 1 ? zones[0] : `(${zones.join(" | ")})`);
        routes.append(element("li", `${labels.join(" → ")} · next ${labels[matched_steps]}`));
      }
      path.append(element("h3", "Active paths"), routes);
    }
    if (policy.decision) {
      const { level, reason, time } = policy.decision;
      const detail = element("span", reason);
      detail.append(element("time", time, "alarm-subtle"));
      decision.replaceChildren(element("span", `L${level}`, "alarm-level"), detail);
    } else {
      decision.textContent = "No active decision";
    }
  }

  const id = decodeURIComponent(location.pathname.split("/")[2]);
  const instancePath = `/api/app-instances/${encodeURIComponent(id)}`;
  const appPath = `/api/apps/${encodeURIComponent(id)}`;
  get("alarm-settings").href = `/?${new URLSearchParams({ view: "apps", instance: id })}`;
  get("alarm-settings").innerHTML = AppDGoIcons.svg("settings");

  let current;
  let notificationBusy = false;
  const notifications = get("alarm-notifications");
  const switches = [...notifications.querySelectorAll('input[type="checkbox"]')];
  const testButtons = [...notifications.querySelectorAll("button[data-notification-test]")];
  const feedback = get("alarm-notification-result");

  function renderNotifications() {
    notifications.hidden = !current?.live;
    if (!current?.live) return;
    get("alarm-telegram-setup").hidden = current.telegram_configured;
    get("alarm-test-hint").hidden = !current.armed;
    for (const control of switches) {
      if (!notificationBusy) control.checked = current.notifications[control.name];
      control.disabled = notificationBusy || (control.name === "telegram" && !current.telegram_configured);
    }
    for (const button of testButtons) {
      button.disabled = notificationBusy || current.armed ||
        (button.dataset.notificationTest === "telegram" && !current.telegram_configured);
    }
  }

  async function requestJSON(path, options) {
    const response = await fetch(path, options);
    const data = await response.json();
    if (!response.ok) throw new Error(data.error || "The request could not be completed.");
    return data;
  }

  async function waitForOperation(id, success, attempts = 60) {
    for (let attempt = 0; attempt < attempts; attempt++) {
      const state = await requestJSON(`/api/operations/${encodeURIComponent(id)}`);
      if (state.finished_at) {
        if (state.status !== success) throw new Error(state.error || "The request failed.");
        return;
      }
      await new Promise(resolve => setTimeout(resolve, 200));
    }
    throw new Error("Still waiting for acknowledgement.");
  }

  async function runNotificationAction(action) {
    notificationBusy = true;
    feedback.textContent = "Working…";
    renderNotifications();
    try {
      feedback.textContent = await action();
    } catch (error) {
      feedback.textContent = error.message;
    } finally {
      notificationBusy = false;
      renderNotifications();
    }
  }

  for (const control of switches) {
    control.addEventListener("change", () => {
      const checked = control.checked;
      const applied = current?.notifications;
      void runNotificationAction(async () => {
        const [instances, apps] = await Promise.all([requestJSON("/api/app-instances"), requestJSON("/api/apps")]);
        const instance = instances.find(item => item.id === id);
        const running = apps.find(item => item.id === id);
        if (!instance || running?.applied_revision !== instance.revision) {
          throw new Error("Apply the pending instance settings first.");
        }
        const { revision, ...saved } = instance;
        const prefs = { ...applied, ...saved.config.notifications, [control.name]: checked };
        saved.config.notifications = prefs;
        const operation = await requestJSON(instancePath, {
          method: "PUT",
          headers: { "Content-Type": "application/json", "X-AppDGo": "1" },
          body: JSON.stringify({ ...saved, expected_revision: revision }),
        });
        await waitForOperation(operation.operation_id, "completed");
        if (current) current.notifications = prefs;
        return "Notification settings saved.";
      });
    });
  }

  for (const button of testButtons) {
    button.addEventListener("click", () => {
      const channel = button.dataset.notificationTest;
      void runNotificationAction(async () => {
        const operation = await requestJSON(`${appPath}/test-notification/${channel}`, {
          method: "POST",
          headers: { "X-AppDGo": "1" },
        });
        await waitForOperation(operation.operation_id, "acknowledged", channel === "image" ? 125 : 60);
        if (channel === "image") return "PageFire accepted the Frigate test image.";
        return channel === "telegram" ? "Home Assistant acknowledged the Telegram test." : "PageFire accepted the test notification.";
      });
    });
  }

  const renderTimeline = () => {
    if (current) renderTimelines(current);
  };
  range.addEventListener("change", renderTimeline);

  async function load() {
    try {
      const response = await fetch(`${appPath}/dashboard-status`);
      if (!response.ok) {
        throw new Error(response.status === 503 ? "Waiting for the alarm instance" : "Could not load the alarm dashboard");
      }
      current = await response.json();
      renderCurrent(current);
      renderTimeline();
      renderIssue(current.issue_history || []);
      renderNotifications();
      if (!current.live) return;
    } catch (error) {
      current = undefined;
      get("alarm-content").hidden = true;
      get("snapshot-label").textContent = error.message;
    }
    window.setTimeout(load, 2000);
  }
  load();
})();
