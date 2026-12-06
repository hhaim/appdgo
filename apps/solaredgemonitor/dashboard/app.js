(() => {
  const instanceID = decodeURIComponent(location.pathname.split("/")[2] || "");
  const instancePath = "/api/app-instances/" + encodeURIComponent(instanceID);
  const statusPath = "/api/apps/" + encodeURIComponent(instanceID) + "/dashboard-status";
  const get = id => document.getElementById(id);
  const log = get("log");
  const switches = [...get("notifications").querySelectorAll("input")];
  let expanded = "";
  let displayed = "";
  let saving = false;
  let refreshGeneration = 0;

  async function api(path, options) {
    const response = await fetch(path, options);
    const body = await response.json();
    if (!response.ok) throw new Error(body.error || "Request failed");
    return body;
  }

  function element(tag, text, className) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    if (className) node.className = className;
    return node;
  }

  function issueRow(issue, timeFormat, dayFormat) {
    const row = element("tr");
    const timeCell = element("td");
    const started = new Date(issue.started_at);
    const timestamp = element("time", timeFormat.format(started), "time");
    timestamp.dateTime = issue.started_at;
    timestamp.append(element("span", dayFormat.format(started)));
    timeCell.append(timestamp);

    const issueCell = element("td");
    const button = element("button", "", "issue");
    button.type = "button";
    button.dataset.issue = issue.id;
    const icons = {
      inverter_fault: "⚡", grid_issue: "∿", missing_telemetry: "◉",
      low_daytime_output: "☀", low_daily_yield: "↓", below_forecast_yield: "↘",
    };
    const icon = element("span", icons[issue.kind] || "!", "issue-icon " + issue.priority);
    icon.setAttribute("aria-hidden", "true");
    const text = element("span");
    let state = "Open";
    if (issue.finding) state = "Daily finding";
    else if (issue.recovered_at) state = "Recovered at " + timeFormat.format(new Date(issue.recovered_at));
    else if (issue.escalated_at) state += " · Escalated at " + timeFormat.format(new Date(issue.escalated_at));
    text.append(element("strong", issue.summary), element("small", state));
    const chevron = element("span", "⌄", "chevron");
    chevron.setAttribute("aria-hidden", "true");
    button.append(icon, text, chevron);
    issueCell.append(button);

    const priorityCell = element("td");
    priorityCell.append(element("span", issue.priority === "high" ? "High" : "Mid", "priority " + issue.priority));
    row.append(timeCell, issueCell, priorityCell);

    const detail = element("tr", "", "detail");
    detail.id = "details-" + issue.id;
    button.setAttribute("aria-controls", detail.id);
    const detailCell = element("td");
    detailCell.colSpan = 3;
    const content = element("article");
    if (issue.details) content.append(element("p", issue.details));
    const timeline = element("ol");
    for (const [at, label, evidence] of [
      [issue.condition_since, "Condition first observed", ""],
      [issue.started_at, issue.finding ? "Daily finding" : "Opened at mid priority", ""],
      [issue.escalated_at, "Escalated to high priority", issue.escalation_details],
      [issue.recovered_at, "Recovered", issue.recovery_details],
    ]) {
      if (!at) continue;
      const item = element("li");
      const point = new Date(at);
      const when = element("time", dayFormat.format(point) + " " + timeFormat.format(point));
      when.dateTime = at;
      item.append(when, document.createTextNode(" · " + label));
      if (evidence) item.append(element("p", evidence));
      timeline.append(item);
    }
    content.append(timeline);
    detailCell.append(content);
    detail.append(detailCell);
    return [row, detail];
  }

  function showExpanded() {
    for (const button of log.querySelectorAll("button.issue")) {
      const isOpen = button.dataset.issue === expanded;
      button.setAttribute("aria-expanded", String(isOpen));
      get(button.getAttribute("aria-controls")).hidden = !isOpen;
    }
  }

  log.addEventListener("click", event => {
    const button = event.target.closest("button.issue");
    if (!button) return;
    expanded = expanded === button.dataset.issue ? "" : button.dataset.issue;
    showExpanded();
  });

  async function refresh() {
    const generation = ++refreshGeneration;
    try {
      const state = await api(statusPath);
      if (generation !== refreshGeneration) return;
      const status = get("status");
      status.dataset.state = state.status;
      status.textContent = {
        all_clear: "All clear", unknown: "Status unknown", checking: "Checking inverter",
        issues: state.open + (state.open === 1 ? " open issue" : " open issues"),
      }[state.status];
      get("open").textContent = state.open;
      get("issues").textContent = state.weekly.issues;
      get("escalations").textContent = state.weekly.escalations;
      const timeFormat = new Intl.DateTimeFormat(undefined, {
        timeZone: state.timezone, hour: "2-digit", minute: "2-digit", hourCycle: "h23",
      });
      const dayFormat = new Intl.DateTimeFormat("en-GB", { timeZone: state.timezone, day: "numeric", month: "short" });
      const gap = get("gap");
      gap.hidden = !state.gap_at;
      if (state.gap_at) {
        const at = new Date(state.gap_at);
        gap.textContent = "Observation gap after " + dayFormat.format(at) + " " + timeFormat.format(at);
      }
      const recent = state.recent || [];
      const key = JSON.stringify([state.timezone, recent]);
      if (key !== displayed) {
        displayed = key;
        const focused = document.activeElement?.dataset.issue;
        if (recent.length) {
          log.replaceChildren(...recent.flatMap(issue => issueRow(issue, timeFormat, dayFormat)));
          showExpanded();
          [...log.querySelectorAll("button.issue")].find(button => button.dataset.issue === focused)?.focus();
        } else {
          const row = element("tr");
          const cell = element("td", "No issues in the past 7 days", "empty");
          cell.colSpan = 3;
          row.append(cell);
          log.replaceChildren(row);
        }
      }
      if (!saving) {
        for (const control of switches) {
          control.checked = !!state.notifications[control.name];
          control.disabled = false;
        }
      }
    } catch {
      if (generation !== refreshGeneration) return;
      get("status").dataset.state = "unknown";
      get("status").textContent = "Status unknown";
      for (const control of switches) control.disabled = true;
    }
  }

  get("notifications").addEventListener("change", async event => {
    const control = event.target;
    const checked = control.checked;
    const feedback = get("save-status");
    saving = true;
    for (const input of switches) input.disabled = true;
    feedback.textContent = "Saving…";
    try {
      const [instances, apps] = await Promise.all([api("/api/app-instances"), api("/api/apps")]);
      const instance = instances.find(item => item.id === instanceID);
      const running = apps.find(item => item.id === instanceID);
      if (!instance || running?.applied_revision !== instance.revision) {
        throw new Error("Save or apply pending edits in App instances first.");
      }
      instance.config.notifications[control.name] = checked;
      const { revision, ...configuration } = instance;
      const saved = await api(instancePath, {
        method: "PUT",
        headers: { "Content-Type": "application/json", "X-AppdGo": "1" },
        body: JSON.stringify({ ...configuration, expected_revision: revision }),
      });
      feedback.textContent = "Waiting for confirmation…";
      for (let i = 0; i < 50; i++) {
        const result = await api("/api/operations/" + encodeURIComponent(saved.operation_id));
        if (result.finished_at) {
          if (result.status !== "completed") throw new Error(result.error || "The setting could not be saved.");
          feedback.textContent = result.result?.restart_required ? "Saved. Other settings need an app restart." : "Saved";
          return;
        }
        await new Promise(resolve => setTimeout(resolve, 100));
      }
      throw new Error("The save is still pending.");
    } catch (error) {
      feedback.textContent = error.message;
    } finally {
      saving = false;
      await refresh();
      if (!control.disabled) control.focus();
    }
  });

  refresh();
  setInterval(refresh, 3000);
})();
