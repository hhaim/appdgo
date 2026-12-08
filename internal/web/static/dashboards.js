"use strict";
(() => {
  const path = "/api/dashboards";
  const grid = $("dashboard-grid");
  const search = $("dashboard-search");
  const edit = $("edit-dashboard-layout");
  const save = $("save-dashboard-layout");
  const cancel = $("discard-dashboard-layout");
  let saved, draft, loading = false, saving = false, dragged = "";
  const cardResizeObserver = typeof ResizeObserver === "function" ? new ResizeObserver(stackCards) : null;
  grid.classList.toggle("is-stacked", !!cardResizeObserver);

  function stackCards() {
    const cards = [...grid.children];
    const heights = cards.map(card => card.getBoundingClientRect().height);
    const gap = parseFloat(getComputedStyle(grid).rowGap);
    const columnHeights = [0, 0];
    // Offset cards from the top of one grid row while keeping them in saved DOM order.
    cards.forEach((card, index) => {
      const column = index % 2;
      card.style.setProperty("--dashboard-offset", `${columnHeights[column]}px`);
      columnHeights[column] += heights[index] + gap;
    });
  }

  function feedback(message, error = false) {
    const status = $("dashboard-feedback");
    status.textContent = message;
    status.classList.toggle("error", error);
    status.hidden = !message;
  }

  function filter(entries) {
    return entries.filter(entry => matchesSearch(search.value, [entry.name, entry.id, entry.type, entry.type_name, entry.room_name, ...(entry.tags || [])]));
  }

  function render() {
    edit.hidden = !!draft;
    edit.disabled = loading || !saved?.entries.length;
    save.hidden = cancel.hidden = !draft;
    save.disabled = cancel.disabled = saving;
    grid.classList.toggle("is-editing", !!draft);
    if (!saved) return;
    cardResizeObserver?.disconnect();
    const entries = filter(draft || saved.entries.filter(entry => !entry.hidden));
    if (!entries.length) {
      const message = search.value.trim() ? "No dashboards match your search." : saved.entries.length ? "All dashboards are hidden. Edit the layout to show them." : "No app instances provide a dashboard yet.";
      grid.innerHTML = `<p class="empty-state">${message}</p>`;
      return;
    }
    grid.innerHTML = entries.map((entry, index) => {
      const name = esc(entry.name), id = esc(entry.id), url = esc(entry.url);
      const details = [entry.room_name, ...(entry.tags || [])].filter(Boolean).map(esc).join(" · ");
      const disabled = saving ? "disabled" : "";
      const handle = draft && !saving ? '<span class="dashboard-grip" draggable="true" aria-hidden="true" title="Drag to move">⠿</span>' : "";
      const actions = draft ? `<div class="app-actions dashboard-card-actions">
        <label><input type="checkbox" data-dashboard-visible ${entry.hidden ? "" : "checked"} ${disabled}>Visible</label>
        <button type="button" class="icon-button" data-dashboard-move="-1" aria-label="Move ${name} earlier" title="Move ${name} earlier" ${index === 0 ? "disabled" : disabled}>${AppDGoIcons.svg("up")}</button>
        <button type="button" class="icon-button" data-dashboard-move="1" aria-label="Move ${name} later" title="Move ${name} later" ${index === entries.length - 1 ? "disabled" : disabled}>${AppDGoIcons.svg("down")}</button>
        </div>` :
        entry.enabled ? `<a href="${url}">Open ↗</a>` : "";
      const content = entry.hidden ? "" : entry.enabled ? `<iframe src="${url}" title="${name} dashboard" loading="lazy" ${draft ? 'inert tabindex="-1"' : ""}></iframe>` : '<p class="empty-state">Instance disabled</p>';
      return `<article class="panel dashboard-card" data-dashboard-id="${id}"><header class="panel-heading">${handle}<div class="dashboard-name"><h2>${name}</h2>${details ? `<p>${details}</p>` : ""}</div>${actions}</header>${content}</article>`;
    }).join("");
    if (cardResizeObserver && grid.children.length > 1) {
      stackCards();
      for (const card of grid.children) cardResizeObserver.observe(card, { box: "border-box" });
    }
  }

  window.loadDashboards = async () => {
    if (loading || draft) return;
    loading = true;
    feedback("Loading dashboards…");
    render();
    try {
      saved = await api(path);
      feedback("");
    } catch (error) {
      feedback(error.message, true);
    } finally {
      loading = false;
      render();
    }
  };

  function card(target) { return target.closest("[data-dashboard-id]"); }

  function move(id, target) {
    if (!draft || saving || id === target) return;
    const from = draft.findIndex(entry => entry.id === id);
    const to = draft.findIndex(entry => entry.id === target);
    if (from < 0 || to < 0) return;
    const [entry] = draft.splice(from, 1);
    draft.splice(to, 0, entry);
    render();
  }

  search.addEventListener("input", render);
  edit.addEventListener("click", () => {
    draft = saved.entries.map(entry => ({ ...entry }));
    feedback("Drag a handle or use the arrows to move a dashboard. Use Visible to show or hide it.");
    render();
    grid.querySelector("input, button")?.focus();
  });
  cancel.addEventListener("click", async () => {
    draft = null;
    await window.loadDashboards();
    edit.focus();
  });
  save.addEventListener("click", async () => {
    saving = true;
    render();
    feedback("Saving layout…");
    try {
      const entries = draft.map(({id, hidden}) => ({id, hidden}));
      const result = await command(path, "PUT", {expected_revision: saved.revision, entries});
      if (result.status !== "completed") throw new Error("The save is still pending. Check Recent activity for its result.");
      draft = null;
      await window.loadDashboards();
      feedback("Layout saved.");
      edit.focus();
    } catch (error) {
      feedback(error.status === 409 ? "The saved layout changed. Cancel to load the latest layout before editing again." : error.message, true);
    } finally {
      saving = false;
      render();
    }
  });
  grid.addEventListener("change", event => {
    if (!draft || saving || !event.target.matches("[data-dashboard-visible]")) return;
    const id = card(event.target).dataset.dashboardId;
    draft.find(entry => entry.id === id).hidden = !event.target.checked;
    render();
    [...grid.querySelectorAll("[data-dashboard-visible]")].find(input => card(input).dataset.dashboardId === id)?.focus();
  });
  grid.addEventListener("click", event => {
    const button = event.target.closest("[data-dashboard-move]");
    if (!button || !draft || saving) return;
    const id = card(button).dataset.dashboardId;
    const entries = filter(draft);
    const target = entries[entries.findIndex(entry => entry.id === id) + Number(button.dataset.dashboardMove)];
    if (!target) return;
    move(id, target.id);
    const moved = [...grid.children].find(node => node.dataset.dashboardId === id);
    (moved?.querySelector(`[data-dashboard-move="${button.dataset.dashboardMove}"]:not(:disabled)`) || moved?.querySelector("[data-dashboard-move]:not(:disabled)"))?.focus();
  });
  grid.addEventListener("dragstart", event => {
    if (!draft || !event.target.matches(".dashboard-grip")) return;
    dragged = card(event.target).dataset.dashboardId;
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData("text/plain", dragged);
  });
  grid.addEventListener("dragover", event => {
    const target = card(event.target);
    if (!dragged || !target || target.dataset.dashboardId === dragged) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = "move";
    grid.querySelector(".dashboard-drop")?.classList.remove("dashboard-drop");
    target.classList.add("dashboard-drop");
  });
  grid.addEventListener("drop", event => {
    const target = card(event.target);
    if (!dragged || !target) return;
    event.preventDefault();
    move(dragged, target.dataset.dashboardId);
    dragged = "";
    grid.querySelector(".dashboard-drop")?.classList.remove("dashboard-drop");
  });
  grid.addEventListener("dragend", () => {
    dragged = "";
    grid.querySelector(".dashboard-drop")?.classList.remove("dashboard-drop");
  });
  grid.addEventListener("load", event => {
    const frame = event.target;
    if (!frame.matches("iframe")) return;
    const body = frame.contentDocument?.body;
    const Observer = frame.contentWindow?.ResizeObserver;
    if (!body || !Observer) return;
    new Observer(() => {
      const height = Math.ceil(body.getBoundingClientRect().height);
      if (height > 0) frame.style.height = `${Math.min(height, 1200)}px`;
    }).observe(body);
  }, true);
  if (initialized && !$("dashboards-view").hidden) window.loadDashboards();
})();
