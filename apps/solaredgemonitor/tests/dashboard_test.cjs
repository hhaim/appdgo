const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const { JSDOM } = require("jsdom");

const assets = path.join(__dirname, "../dashboard");

test("SolarEdge dashboard expands one issue and saves a notification toggle on the live revision", async () => {
  const view = {
    status: "issues", open: 1, timezone: "Asia/Jerusalem",
    weekly: { issues: 2, escalations: 1 },
    recent: [
      { id: "fault", kind: "inverter_fault", summary: "Grid overvoltage", priority: "high",
        started_at: "2026-12-06T11:00:00Z", escalated_at: "2026-12-06T11:15:00Z", details: "L2 257 V" },
      { id: "telemetry", kind: "missing_telemetry", summary: "Telemetry unavailable", priority: "mid",
        started_at: "2026-12-05T09:24:00Z", recovered_at: "2026-12-05T09:46:00Z" },
    ],
    notifications: { inverter_fault: true },
  };
  const instance = { id: "solar", type: "solaredge-monitor", name: "SolarEdge", revision: 7,
    enabled: true, config: { notifications: { inverter_fault: true }, limits: { fault_escalation_minutes: 15 } } };
  let saved;
  const dom = new JSDOM(fs.readFileSync(path.join(assets, "index.html"), "utf8"), {
    url: "http://localhost:8080/dashboards/solar/",
    runScripts: "outside-only",
  });
  const { window } = dom;
  try {
    window.setInterval = () => {};
    window.fetch = async (url, options) => {
      const json = body => ({ ok: true, json: async () => body });
      switch (url) {
        case "/api/apps/solar/dashboard-status": return json(view);
        case "/api/app-instances": return json([instance]);
        case "/api/apps": return json([{ id: "solar", applied_revision: 7 }]);
        case "/api/app-instances/solar":
          saved = JSON.parse(options.body);
          assert.equal(options.method, "PUT");
          assert.equal(options.headers["X-AppdGo"], "1");
          return json({ operation_id: "save-8" });
        case "/api/operations/save-8":
          view.notifications.inverter_fault = false;
          return json({ status: "completed", finished_at: "now", result: { restart_required: false } });
        default: throw new Error("unexpected request " + url);
      }
    };
    window.eval(fs.readFileSync(path.join(assets, "app.js"), "utf8"));
    await new Promise(setImmediate);
    const doc = window.document;
    const buttons = [...doc.querySelectorAll("button.issue")];
    assert.equal(doc.getElementById("status").textContent, "1 open issue");
    assert.equal(doc.querySelector(".time").firstChild.textContent, "13:00");
    assert.equal(buttons.length, 2);
    buttons[0].click();
    assert.equal(doc.getElementById("details-fault").hidden, false);
    assert.match(doc.getElementById("details-fault").textContent, /L2 257 V/);
    buttons[1].click();
    assert.equal(doc.getElementById("details-fault").hidden, true);
    assert.equal(doc.getElementById("details-telemetry").hidden, false);
    const faultSwitch = doc.querySelector('input[name="inverter_fault"]');
    faultSwitch.click();
    await new Promise(setImmediate);
    assert.equal(saved.expected_revision, 7);
    assert.equal(saved.config.notifications.inverter_fault, false);
    assert.equal(saved.config.limits.fault_escalation_minutes, 15);
    assert.equal(doc.getElementById("save-status").textContent, "Saved");
    assert.equal(doc.getElementById("details-telemetry").hidden, false);
  } finally {
    window.close();
  }
});
