"use strict";
(() => {
  const get = id => document.getElementById(id);
  const range = get("alarm-range");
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
    const seconds = (time + day) % day;
    const hour = Math.floor(seconds / 3600);
    const minute = Math.floor(seconds / 60) % 60;
    const second = seconds % 60;
    const parts = second ? [hour, minute, second] : [hour, minute];
    const label = parts.map(part => String(part).padStart(2, "0")).join(":");
    return time < 0 ? `${label} yesterday` : label;
  }

  function renderZones(zones, now) {
    const minutes = Number(range.value) * 60;
    const width = minutes * 60;
    const cutoff = now - width;
    get("alarm-axis").replaceChildren(...[1, 0.75, 0.5, 0.25, 0].map((fraction, index) => {
      const elapsed = minutes * fraction;
      const text = elapsed === 0 ? "Now" : elapsed % 60 ? `−${elapsed}m` : `−${elapsed / 60}h`;
      return element("span", text, index % 2 ? "alarm-minor-tick" : "");
    }));

    get("alarm-zones").replaceChildren(...zones.map(zone => {
      const row = element("div");
      const track = element("div", "", "alarm-track");
      const heading = element("div", "", "alarm-zone-heading");
      const name = element("span", "", "alarm-zone-name");
      name.append(element("code", zone.id), ` ${zone.name}`);
      track.setAttribute("role", "img");
      let start = cutoff;
      let state = "no data";
      const descriptions = [];

      function addMark(end) {
        const styleState = state === "no data" ? "unavailable" : state;
        const mark = element("span", "", `alarm-mark alarm-${styleState}`);
        const description = `${state} from ${clockLabel(start)} to ${end === now ? "now" : clockLabel(end)}`;
        mark.style.setProperty("--from", `${100 * (start - cutoff) / width}%`);
        mark.style.setProperty("--span", `${100 * (end - start) / width}%`);
        mark.title = description;
        if (state !== "off" && now - start < 10 && end === now) mark.classList.add("alarm-now");
        track.append(mark);
        descriptions.push(description);
      }

      for (const [clock, nextState, age] of zone.changes) {
        const seconds = clockSeconds(clock);
        const time = age === undefined ? (seconds > now ? seconds - day : seconds) : now - age;
        if (time > cutoff) {
          addMark(time);
          start = time;
        }
        state = nextState;
      }
      addMark(now);
      const current = element("span", state[0].toUpperCase() + state.slice(1), "alarm-zone-state");
      if (state === "on") current.dataset.on = "";
      track.setAttribute("aria-label", `${zone.name}. ${descriptions.join("; ")}.`);
      heading.append(name, current);
      row.append(heading, track);
      return row;
    }));
  }

  function renderCurrent(snapshot) {
    get("snapshot-label").textContent = snapshot.live ? `Updated ${snapshot.as_of}` : `Mock alarm · Sample snapshot ${snapshot.as_of}`;
    const masked = snapshot.mode === "Masked";
    badge("alarm-mode", snapshot.armed ? "lock" : "unlock", snapshot.armed ? "Armed" : masked ? "Disarmed · Masked" : "Disarmed");
    const period = snapshot.mode === "Armed_day" ? "Day" : snapshot.mode === "Armed_night" ? "Night" : snapshot.period;
    const label = snapshot.live ? period : [snapshot.mode, period].filter(Boolean).join(" · ");
    badge("alarm-period", period === "Night" ? "moon" : "sun", label);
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
      get("deadline-label").textContent = `${label} ${time}`;
      get("deadline-remaining").textContent = `${remaining_seconds}s left`;
    }

    const path = get("current-trigger");
    if (snapshot.trigger.length) {
      const root = element("ol", "", "alarm-path");
      let parent = root;
      snapshot.trigger.forEach(({ zone, time }, i) => {
        const item = element("li");
        const name = snapshot.zones.find(entry => entry.id === zone)?.name;
        item.append(element("time", time, "alarm-subtle"), element("code", zone), name ? ` ${name}` : "");
        parent.append(item);
        if (i < snapshot.trigger.length - 1) {
          parent = element("ol");
          item.append(parent);
        }
      });
      path.replaceChildren(root);
    } else {
      path.textContent = "No active trigger";
    }
    if (snapshot.active_paths?.length) {
      const routes = element("ul");
      for (const { steps, matched_steps } of snapshot.active_paths) {
        const labels = steps.map(zones => zones.length === 1 ? zones[0] : `(${zones.join(" | ")})`);
        routes.append(element("li", `${labels.join(" → ")} · next ${labels[matched_steps]}`));
      }
      path.append(element("h3", "Active paths"), routes);
    }
    const decision = get("current-decision");
    if (snapshot.decision) {
      const { level, reason, time } = snapshot.decision;
      const detail = element("span", reason);
      detail.append(element("time", time, "alarm-subtle"));
      decision.replaceChildren(element("span", `L${level}`, "alarm-level"), detail);
    } else {
      decision.textContent = "No active decision";
    }
    get("alarm-content").hidden = false;
  }

  const id = decodeURIComponent(location.pathname.split("/")[2]);
  get("alarm-settings").href = `/?${new URLSearchParams({ view: "apps", instance: id })}`;
  get("alarm-settings").innerHTML = AppDGoIcons.svg("settings");

  let current;
  const renderTimeline = () => {
    if (current) renderZones(current.zones, clockSeconds(current.as_of));
  };
  range.addEventListener("change", renderTimeline);

  async function load() {
    try {
      const response = await fetch(`/api/apps/${encodeURIComponent(id)}/dashboard-status`);
      if (!response.ok) {
        throw new Error(response.status === 503 ? "Waiting for the alarm instance" : "Could not load the alarm dashboard");
      }
      current = await response.json();
      renderCurrent(current);
      renderTimeline();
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
