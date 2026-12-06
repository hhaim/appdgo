(() => {
  const instance = location.pathname.split('/')[2];
  const path = `/api/apps/${instance}/dashboard-status`;
  const get = id => document.getElementById(id);
  const issues = get('issues');
  let expanded = '';
  let signature = '';
  let lastRefresh = '';

  const statuses = {
    all_clear: 'All clear', unknown: 'Status unknown', checking: 'Checking rules', delivery_pending: 'Delivery needs attention',
  };
  const phases = { clear: 'Clear', open: 'Open', qualifying: 'Qualifying', waiting_sample: 'Waiting for first sample', unavailable: 'Unavailable' };
  const receipts = {
    applied: 'Accepted by PageFire', already_seen: 'Already accepted', duplicate_active: 'Incident already open',
    not_active: 'No active incident', ha_acknowledged: 'Home Assistant acknowledged', queued: 'Queued',
    sending: 'Awaiting receipt', retrying: 'Retry pending', failed: 'Failed', outcome_unknown: 'Outcome unknown', skipped: 'Skipped',
  };

  function element(tag, value = '', className = '') {
    const node = document.createElement(tag);
    node.textContent = value;
    if (className) node.className = className;
    return node;
  }

  function syncExpanded() {
    for (const button of issues.querySelectorAll('button[data-issue]')) {
      const visible = button.dataset.issue === expanded;
      button.setAttribute('aria-expanded', String(visible));
      get(button.getAttribute('aria-controls')).hidden = !visible;
    }
  }

  issues.addEventListener('click', event => {
    const button = event.target.closest('button[data-issue]');
    if (!button) return;
    expanded = expanded === button.dataset.issue ? '' : button.dataset.issue;
    syncExpanded();
  });

  function receiptTable(deliveries) {
    const table = element('table');
    table.setAttribute('aria-label', 'Notification receipts');
    const header = table.createTHead().insertRow();
    for (const column of ['Route', 'Opening', 'Recovery']) {
      const cell = element('th', column);
      cell.scope = 'col';
      header.append(cell);
    }
    const body = table.createTBody();
    for (const [id, delivery] of Object.entries(deliveries)) {
      const row = body.insertRow();
      row.insertCell().textContent = id;
      for (const attempt of [delivery.opening, delivery.recovery]) {
        const cell = row.insertCell();
        cell.textContent = receipts[attempt?.status] || '–';
        if (attempt?.error) cell.append(element('div', attempt.error, 'secondary'));
      }
    }
    return table;
  }

  function issueRows(episode, format) {
    const row = element('tr');
    const opened = row.insertCell();
    const timestamp = element('time', format.time(episode.started));
    timestamp.dateTime = episode.started;
    opened.append(timestamp, element('p', format.day(episode.started), 'secondary'));
    const button = element('button', '', 'issue');
    const content = element('span');
    const state = episode.recovered ? `Recovered at ${format.time(episode.recovered)}` : 'Open';
    content.append(element('strong', episode.summary), element('span', state, 'secondary'));
    const chevron = element('span', '⌄', 'chevron');
    chevron.setAttribute('aria-hidden', 'true');
    button.append(content, chevron);
    button.type = 'button';
    button.dataset.issue = episode.id;
    button.setAttribute('aria-controls', `details-${episode.id}`);
    row.insertCell().append(button);
    const priority = episode.priority;
    row.insertCell().append(element('span', priority[0].toUpperCase() + priority.slice(1), `status ${priority}`));

    const detail = element('tr', '', 'detail');
    detail.id = `details-${episode.id}`;
    detail.hidden = true;
    const cell = detail.insertCell();
    cell.colSpan = 3;
    cell.append(element('p', `${episode.rule} · ${episode.entity}`, 'secondary'));
    const timeline = element('ol');
    if (episode.since !== episode.started) timeline.append(element('li', `${format.time(episode.since)} · First matching observation`));
    timeline.append(element('li', `${format.time(episode.started)} · Opened at ${episode.reading}`));
    if (episode.recovered) timeline.append(element('li', `${format.time(episode.recovered)} · ${episode.recovery}`));
    cell.append(timeline);
    if (episode.observation_gap) cell.append(element('p', 'Sensor observations were interrupted during this issue.', 'secondary'));
    if (Object.keys(episode.deliveries).length) cell.append(receiptTable(episode.deliveries));
    return [row, detail];
  }

  function renderRules(rules, format) {
    const rows = rules.map(rule => {
      const row = element('li');
      const sensor = element('div');
      sensor.append(element('strong', rule.label), element('span', rule.entity, 'secondary'),
        element('span', `${rule.category.replace('_', ' ')} · ${rule.priority}`, 'secondary'));
      const info = element('div');
      info.append(element('strong', phases[rule.phase]), element('span', rule.value || 'No reading'));
      const operator = { eq: '=', lt: '<', gt: '>' }[rule.operator];
      const condition = [operator, rule.threshold, rule.unit].filter(Boolean).join(' ');
      info.append(element('span', `${condition} · ${rule.for_seconds ? `${rule.for_seconds} s hold` : 'Immediate'}`, 'secondary'));
      if (rule.unavailable) info.append(element('span', rule.unavailable, 'secondary'));
      if (rule.deadline) info.append(element('span', `Eligible at ${format.time(rule.deadline)}`, 'secondary'));
      if (rule.opened_at) info.append(element('span', `Open since ${format.time(rule.opened_at)}`, 'secondary'));
      if (rule.next_sample) info.append(element('span', `Next sample ${format.time(rule.next_sample)}`, 'secondary'));
      for (const route of rule.routes || []) {
        const opening = route.opening ? `Opening: ${receipts[route.opening]}` : '';
        const recovery = route.recovery ? `Recovery: ${receipts[route.recovery]}` : '';
        const label = `${route.id}${route.previous ? ' (previous episode)' : ''}`;
        sensor.append(element('span', [label, opening, recovery].filter(Boolean).join(' · '), 'secondary'));
      }
      row.append(sensor, info);
      return row;
    });
    get('rule-count').textContent = `${rows.length} evaluations`;
    get('rules').replaceChildren(...rows);
  }

  async function refresh() {
    try {
      const response = await fetch(path, { cache: 'no-store' });
      if (!response.ok) throw new Error('Monitor unavailable');
      const data = await response.json();
      const time = new Intl.DateTimeFormat(undefined, { timeZone: data.timezone, timeStyle: 'medium' });
      const day = new Intl.DateTimeFormat(undefined, { timeZone: data.timezone, day: 'numeric', month: 'short' });
      const format = { time: value => time.format(new Date(value)), day: value => day.format(new Date(value)) };
      lastRefresh = `${format.day(data.observed)} · ${format.time(data.observed)}`;
      get('observed').textContent = `Updated ${lastRefresh}`;
      const status = get('status');
      status.className = `status ${data.status}`;
      status.textContent = data.status === 'issues' ? `${data.open} open ${data.open === 1 ? 'issue' : 'issues'}` : statuses[data.status];
      const next = JSON.stringify([data.open, data.weekly, data.unavailable, data.rules, data.recent, data.timezone]);
      if (next === signature) return;
      signature = next;
      for (const id of ['open', 'weekly', 'unavailable']) get(id).textContent = data[id];
      const focused = document.activeElement?.dataset.issue;
      issues.replaceChildren(...(data.recent || []).flatMap(episode => issueRows(episode, format)));
      if (!issues.childElementCount) {
        const cell = issues.insertRow().insertCell();
        cell.colSpan = 3;
        cell.textContent = 'No issues in the past 7 days';
      }
      syncExpanded();
      if (focused) [...issues.querySelectorAll('button[data-issue]')].find(button => button.dataset.issue === focused)?.focus();
      renderRules(data.rules, format);
    } catch {
      get('status').className = 'status unknown';
      get('status').textContent = 'Status unknown';
      get('observed').textContent = lastRefresh ? `Last update ${lastRefresh}` : 'Waiting for a live connection';
    } finally {
      setTimeout(refresh, 5000);
    }
  }

  refresh();
})();
