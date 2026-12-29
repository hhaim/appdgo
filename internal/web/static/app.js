"use strict";
const $ = id => document.getElementById(id);
const esc = value => String(value ?? "").replace(/[&<>"']/g, ch => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[ch]));
function matchesSearch(query,values) {
  const text=values.filter(Boolean).join(" ").toLowerCase();
  return query.trim().toLowerCase().split(/\s+/).filter(Boolean).every(term=>text.includes(term));
}
const phases = {unconfigured:"Not configured",connecting:"Connecting",authenticating:"Authenticating",synchronizing:"Connected · synchronizing",ready:"Ready",reconnecting:"Reconnecting",auth_error:"Token rejected"};
const activityLimit=20;
const views={
  dashboards:["Dashboards","View the live dashboards provided by your app instances."],
  entities:["Entities","Watch your devices, control their state, and schedule a turn-off."],
  apps:["App instances","Find, configure and tune your automations."],
  "app-types":["App types","An inventory of available automations and their configuration options."],
  activity:["Recent activity",`Latest ${activityLimit} operations, including settings changes, commands, and timer events.`],
  settings:["Settings","Connect Home Assistant and choose how time is displayed."]
};
let snapshot, initialized=false, dirty=false, polling=false, pendingSettings=false, formRevision=0;
let mqttRevision=0, mqttDirty=false, mqttBusy=false;
let frigateRevision=0, frigateDirty=false, frigateBusy=false;
const busyEntities=new Set();

api("/api/profile").then(value=>{
  $("profile-name").textContent=value.profile==="sim"?"Simulation":"Real";
  if(value.profile==="sim"&&value.simulator_url){$("simulator-link").href=value.simulator_url;$("simulator-link").hidden=false;}
}).catch(err=>notice(err.message,true));

function notice(message,error=false) { $("notice").textContent=message; $("notice").classList.toggle("error",error); $("notice").hidden=!message; }
function showView(view) {
  for(const name of Object.keys(views)) $(name+"-view").hidden=name!==view;
  document.querySelectorAll("[data-view]").forEach(el=>{
    const active=el.dataset.view===view;
    el.classList.toggle("active",active);
    if(active) el.setAttribute("aria-current","page");
    else el.removeAttribute("aria-current");
  });
  const [title,description]=views[view];
  $("page-name").textContent=$("page-title").textContent=title;
  $("page-description").textContent=description;
  if(view==="dashboards") window.loadDashboards?.();
  if(view==="settings") loadFrigate();
}
async function api(path,method="GET",body,contentType="application/json") {
  const response=await fetch(path,{method,headers:{"Content-Type":contentType,"X-AppdGo":"1"},body:contentType==="application/json"?JSON.stringify(body):body});
  const result=await response.json().catch(()=>({error:`Request failed (${response.status})`}));
  if(!response.ok) {const error=new Error(result.error||`Request failed (${response.status})`);error.status=response.status;throw error;}
  return result;
}
async function waitOperation(id) {
  for(let i=0;i<100;i++) {
    const op=await api("/api/operations/"+encodeURIComponent(id));
    if(op.finished_at) {
      if(["failed","conflict","unknown"].includes(op.status)) throw new Error(op.error||op.status);
      return op;
    }
    await new Promise(resolve=>setTimeout(resolve,250));
  }
  return {status:"pending"};
}
async function command(path,method="POST",body) { const result=await api(path,method,body); return result.operation_id?waitOperation(result.operation_id):result; }
function time(value) {
  if(!value) return "—";
  try { return new Intl.DateTimeFormat(undefined,{dateStyle:"short",timeStyle:"medium",timeZone:snapshot?.settings.timezone||"UTC"}).format(new Date(value)); } catch { return "—"; }
}
function settingsInput() {
  const result={expected_revision:formRevision,hass_url:$("hass-url").value,timezone:$("timezone").value};
  if($("access-token").value) result.access_token=$("access-token").value;
  return result;
}
function renderMQTT(view) {
  if(!view||!$("mqtt-form")) return;
  if(!mqttDirty&&!mqttBusy) {
    mqttRevision=view.revision;
    $("mqtt-enabled").checked=view.enabled;
    $("mqtt-host").value=view.host;
    $("mqtt-port").value=view.port;
    $("mqtt-tls").checked=view.tls;
    $("mqtt-username").value=view.username;
    $("mqtt-prefix").value=view.discovery_prefix;
    $("mqtt-birth").value=view.birth_topic;
  }
  $("mqtt-password").placeholder=view.password_configured?"Saved password · enter only to replace":"Optional";
  $("mqtt-clear-label").hidden=!view.password_configured;
  const status=view.status;
  const phases={disabled:"Disabled",connecting:"Connecting",connected:"Connected",waiting_for_ha:"Connected · waiting for Home Assistant",reconnecting:"Reconnecting"};
  $("mqtt-status").textContent=[phases[status.phase]||status.phase, `Saved revision ${view.revision} / applied ${status.applied_revision}`, status.last_sync&&`Last sync ${time(status.last_sync)}`, status.error].filter(Boolean).join(" · ");
}
function mqttSettingsInput() {
  const input={expected_revision:mqttRevision,enabled:$("mqtt-enabled").checked,host:$("mqtt-host").value,port:Number($("mqtt-port").value),tls:$("mqtt-tls").checked,username:$("mqtt-username").value,discovery_prefix:$("mqtt-prefix").value,birth_topic:$("mqtt-birth").value};
  if($("mqtt-clear").checked) input.password="";
  else if($("mqtt-password").value) input.password=$("mqtt-password").value;
  return input;
}
async function submitMQTT(test) {
  const form=$("mqtt-form");
  if(mqttBusy||!form.reportValidity()) return;
  mqttBusy=true;
  for(const field of form.elements) field.disabled=true;
  try {
    const op=await command(test?"/api/settings/mqtt/test":"/api/settings/mqtt",test?"POST":"PUT",mqttSettingsInput());
    if(op.status==="pending") notice("MQTT operation is still pending. Check recent activity.");
    else if(test) notice("Draft MQTT connection test passed.");
    else {
      mqttDirty=false;
      $("mqtt-password").value="";
      $("mqtt-clear").checked=false;
      notice("MQTT settings saved. Connection progress is shown below.");
    }
  } catch(err) { notice(err.message,true); }
  finally {
    mqttBusy=false;
    for(const field of form.elements) field.disabled=false;
    await refresh();
  }
}
function renderEntities() {
  const rows=new Map((snapshot.app_entities??[]).map(e=>[e.entity_id,e]));
  for(const manual of snapshot.entities) {
    rows.set(manual.entity_id,{...rows.get(manual.entity_id),...manual,manual:true});
  }
  $("entity-count").textContent=rows.size;
  if(document.activeElement?.matches(".timer-minutes")) return;
  const delays=new Map([...document.querySelectorAll(".timer-minutes")].map(el=>[el.dataset.id,el.value]));
  $("empty-entities").hidden=rows.size>0;
  $("entity-rows").innerHTML=[...rows.values()].sort((a,b)=>a.entity_id.localeCompare(b.entity_id)).map(e=>{
    const id=esc(e.entity_id), state=e.state, usable=state.usable&&snapshot.status.ready;
    const name=e.name||state.attributes?.friendly_name;
    const source=e.apps?.length?(e.manual?"Auto + Manual":"Auto"):"Manual";
    const owners=e.apps?.map(app=>`<small class="entity-app" title="${esc(app.id)}">${esc(app.name||app.id)}</small>`).join("")??"";
    const observed=state.value?(snapshot.status.ready?state.value:state.value+" · stale"):"Not observed";
    const controllable=e.manual&&["switch","light","input_boolean","fan","automation","script","scene","media_player"].includes(e.entity_id.split(".")[0]);
    const disabled=!usable||busyEntities.has(e.entity_id), dis=disabled?"disabled":"";
    return `<tr><td>${name?`<span class="entity-title">${esc(name)}</span>`:""}<small class="entity-id">${id}</small></td>
      <td><span class="state-badge">${source}</span>${owners}</td>
      <td><span class="state-badge ${!usable?"unusable":state.value==="on"?"on":""}">${esc(observed)}</span></td>
      <td>${controllable?`<div class="button-group"><button class="icon-button" aria-label="Turn on ${id}" title="Turn on ${id}" data-action="turn_on" data-id="${id}" ${dis}>${AppDGoIcons.svg("power")}</button><button class="icon-button" aria-label="Turn off ${id}" title="Turn off ${id}" data-action="turn_off" data-id="${id}" ${dis}>${AppDGoIcons.svg("off")}</button></div>`:'<span class="muted">Read only</span>'}</td>
      <td>${controllable?`<div class="button-group"><input class="timer-minutes" data-id="${id}" type="number" min="0" max="527040" step="any" value="${esc(delays.get(e.entity_id)||"10")}" aria-label="Minutes until turn off for ${id}"><span>min</span><button class="icon-button" aria-label="Schedule turn-off ${id}" title="Schedule turn-off ${id}" data-action="timer" data-id="${id}" ${dis}>${AppDGoIcons.svg("clock")}</button></div>`:"—"}</td>
      <td>${e.manual?`<button class="danger-button icon-button" data-action="remove" data-id="${id}" ${busyEntities.has(e.entity_id)?"disabled":""} aria-label="Remove ${id}" title="Remove ${id}">${AppDGoIcons.svg("trash")}</button>`:""}</td></tr>`;
  }).join("");
}
function render() {
  const {status,settings,timers,operations}=snapshot, phase=phases[status.phase]||status.phase;
  $("header-status").textContent=$("connection-phase").textContent=phase;
  $("status-dot").classList.toggle("unready",!status.ready);
  $("connection-url").textContent=settings.hass_url||"No server configured";
  const recovery=status.recovery_phase;
  $("recovery-status").textContent=status.automation_restarts_total
    ? `${status.ready?(recovery==="initializing"?"Restarting automations":`${status.apps_running} running · ${status.apps_waiting} waiting · ${status.apps_failed} failed`):"Automations suspended · reconnecting to Home Assistant"}. Restarts: ${status.automation_restarts_total}. Last restart: ${time(status.last_restart_at)}. ${status.recovery_reason||""}${status.recovery_notification_error?" · Notification: "+status.recovery_notification_error:""}`
    : (!status.ready?"Automations are waiting for Home Assistant.":"");
  $("timer-count").textContent=status.active_timers;
  $("ha-off-to-on-count").textContent=status.ha_off_to_on_events_total ?? "—";
  $("ha-service-call-count").textContent=status.ha_service_calls_total ?? "—";
  $("local-time").textContent=time(status.local_time);
  if(!dirty&&!pendingSettings) { formRevision=settings.revision; $("hass-url").value=settings.hass_url||""; $("timezone").value=settings.timezone||Intl.DateTimeFormat().resolvedOptions().timeZone||"UTC"; }
  $("token-help").textContent=settings.token_configured?"Token saved. Leave blank to keep it, or enter a replacement.":"Required for the first connection. The saved token is never shown.";
  $("access-token").placeholder=settings.token_configured?"Saved token · enter only to replace":"Enter a long-lived access token";
  AppDGoIcons.set($("save-button"),"save",settings.revision?"Save and apply":"Save and connect"); $("reconnect-button").disabled=!settings.revision;
  renderMQTT(snapshot.mqtt);
  renderEntities();
  if(window.renderAppInstances) window.renderAppInstances(snapshot.apps);
  else $("app-list").textContent="Loading apps…";
  $("timer-list").innerHTML=timers.length?timers.map(t=>`<div class="list-row"><div><strong>${esc(t.entity_id)}</strong><small>Turn off at ${esc(time(t.deadline))}</small></div><button class="icon-button" aria-label="Cancel turn-off for ${esc(t.entity_id)}" title="Cancel turn-off" data-cancel-timer="${esc(t.handle)}">${AppDGoIcons.svg("close")}</button></div>`).join(""):'<p class="field-help">No scheduled turn-offs.</p>';
  $("operations").innerHTML=operations.length?operations.slice(0,activityLimit).map(op=>`<div class="list-row"><div><strong>${esc(op.kind.replaceAll("_"," "))}</strong><small>${esc(time(op.created_at))}${op.error?" · "+esc(op.error):""}</small></div><span class="state-badge">${esc(op.status)}</span></div>`).join(""):'<p class="field-help">Activity appears here when you save settings, control an entity, or schedule a timer.</p>';
  const details=[["Status",phase],["Server",status.hass_url||"Not configured"],["HA version",status.ha_version||"—"],["Authenticated",status.authenticated?"Yes":"No"],["State stream",status.ready?"Subscriptions active · cache synchronized":"Waiting for synchronization"],["Connected since",time(status.connected_at)],["Last heartbeat",time(status.last_heartbeat_at)],["Settings",`Saved revision ${status.saved_revision} / Applied revision ${status.applied_revision}`],["Reconnect attempts",status.reconnect_attempt],["Automation restarts",status.automation_restarts_total||0],["Execution epoch",status.execution_epoch],["Last automation restart",time(status.last_restart_at)],["Recovery",status.recovery_phase||"—"],["Commands outstanding",status.commands_outstanding||0],["Command payload bytes",status.command_payload_bytes||0],["Commands rejected",status.commands_rejected_total||0],["Last error",status.last_error||"None"],["Storage",status.storage_error||"Healthy"]];
  $("connection-details").innerHTML=details.map(([k,v])=>`<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join("");
  if(!initialized) { initialized=true; const requested=new URLSearchParams(location.search).get("view"); showView(Object.hasOwn(views,requested)?requested:"dashboards"); }
}
async function refresh() {
  if(polling) return; polling=true;
  try { snapshot=await api("/api/snapshot"); render(); } catch(err) { $("header-status").textContent="Service unavailable"; notice(err.message,true); } finally { polling=false; }
}
async function loadFrigate() {
  if (!$('frigate-form') || frigateDirty || frigateBusy) return;
  try {
    const view=await api('/api/settings/frigate');
    if (frigateDirty || frigateBusy) return;
    frigateRevision=view.revision;
    $('frigate-url').value=view.url;
    $('frigate-telegram-chat').value=view.telegram_chat_id;
    $('frigate-telegram-token').placeholder=view.telegram_bot_token_configured ? 'Saved token · enter only to replace' : 'Bot token';
    $('frigate-clear-label').hidden=!view.telegram_bot_token_configured;
    $('test-frigate').disabled=!view.url;
  } catch (err) { notice(err.message,true); }
}
async function submitFrigate(test) {
  const form=$('frigate-form');
  if (frigateBusy || !form.reportValidity()) return;
  const input={url:$('frigate-url').value.trim()};
  if (test && !input.url) return;
  if (!test) {
    input.expected_revision=frigateRevision;
    input.telegram_chat_id=$('frigate-telegram-chat').value.trim();
    if ($('frigate-clear').checked) input.telegram_bot_token='';
    else if ($('frigate-telegram-token').value) input.telegram_bot_token=$('frigate-telegram-token').value;
  }
  frigateBusy=true;
  for (const field of form.elements) field.disabled=true;
  try {
    const op=await command(test ? '/api/settings/frigate/test' : '/api/settings/frigate', test ? 'POST' : 'PUT', input);
    if (op.status==='pending') notice('Frigate operation is still pending. Check recent activity.');
    else if (test) notice('Frigate connection test passed.');
    else {
      frigateDirty=false;
      $('frigate-telegram-token').value='';
      $('frigate-clear').checked=false;
      notice('Frigate settings saved.');
    }
  } catch (err) { notice(err.message,true); }
  finally {
    frigateBusy=false;
    for (const field of form.elements) field.disabled=false;
    $('test-frigate').disabled=!$('frigate-url').value.trim();
    await loadFrigate();
  }
}
$('frigate-form')?.addEventListener('input',event=>{
  frigateDirty=true;
  $('test-frigate').disabled=!$('frigate-url').value.trim();
  if (event.target.id==='frigate-telegram-token') $('frigate-clear').checked=false;
  if (event.target.id==='frigate-clear' && event.target.checked) $('frigate-telegram-token').value='';
});
$('frigate-form')?.addEventListener('submit',event=>{event.preventDefault();submitFrigate(false);});
$('test-frigate')?.addEventListener('click',()=>submitFrigate(true));
document.querySelectorAll("[data-view]").forEach(el=>el.addEventListener("click",()=>showView(el.dataset.view)));
$("settings-form").addEventListener("input",()=>{dirty=true;});
$("settings-form").addEventListener("submit",async event=>{
  event.preventDefault(); if(pendingSettings) return; const input=settingsInput(); pendingSettings=true; for(const field of $("settings-form").elements) field.disabled=true; notice("Saving settings…");
  try { const op=await command("/api/settings/runtime","PUT",input); if(op.status==="pending") { notice("Save is still pending. Check recent activity."); } else { dirty=false; $("access-token").value=""; notice("Settings saved. Connection progress is shown above."); } } catch(err) { notice(err.message,true); }
  finally { pendingSettings=false; for(const field of $("settings-form").elements) field.disabled=false; await refresh(); }
});
$("test-button").addEventListener("click",async()=>{
  const draft=JSON.stringify(settingsInput()); $("test-button").disabled=true; notice("Testing draft connection…");
  try { const op=await command("/api/settings/runtime/test","POST",settingsInput()); notice(draft===JSON.stringify(settingsInput())?(op.status==="pending"?"Test is still running. Check recent activity.":"Draft connection test passed — not saved."):"Settings changed during the test. Test the current draft again."); } catch(err) { notice(err.message,true); }
  finally { $("test-button").disabled=false; await refresh(); }
});
$("reconnect-button").addEventListener("click",async()=>{try { await command("/api/runtime/reconnect"); notice("Reconnect requested."); await refresh(); } catch(err) { notice(err.message,true); }});
$("mqtt-form")?.addEventListener("input",event=>{
  mqttDirty=true;
  if(event.target.id==="mqtt-password") $("mqtt-clear").checked=false;
  if(event.target.id==="mqtt-clear"&&event.target.checked) $("mqtt-password").value="";
});
$("mqtt-form")?.addEventListener("submit",event=>{event.preventDefault();submitMQTT(false);});
$("test-mqtt")?.addEventListener("click",()=>submitMQTT(true));
$("entity-form").addEventListener("submit",async event=>{
  event.preventDefault(); const button=event.submitter; button.disabled=true;
  try { await command("/api/entities","POST",{entity_id:$("entity-id").value.trim(),name:$("entity-name").value.trim()}); $("entity-form").reset(); notice("Entity saved. Its state stream is synchronizing."); await refresh(); } catch(err) { notice(err.message,true); } finally { button.disabled=false; }
});
$("entity-rows").addEventListener("click",async event=>{
  const button=event.target.closest("button[data-action]"); if(!button) return;
  const id=button.dataset.id, action=button.dataset.action, base="/api/entities/"+encodeURIComponent(id);
  const field=[...document.querySelectorAll(".timer-minutes")].find(el=>el.dataset.id===id), minutes=Number(field?.value);
  busyEntities.add(id); renderEntities();
  try {
    if(action==="remove") { await command(base,"DELETE"); notice("Entity removed."); }
    else if(action==="timer") { if(!field?.value||!Number.isFinite(minutes)||minutes<0) throw new Error("Enter a valid nonnegative delay."); await command(base+"/timer","POST",{seconds:minutes*60}); notice("Relative turn-off timer scheduled."); }
    else { const op=await command(base+"/action","POST",{action}); notice(op.status==="pending"?"Command is still pending. Check recent activity.":"Home Assistant acknowledged the command. Observed state is shown separately."); }
  } catch(err) { notice(err.message,true); } finally { busyEntities.delete(id); await refresh(); }
});
$("timer-list").addEventListener("click",async event=>{
  const button=event.target.closest("button[data-cancel-timer]"); if(!button) return;
  try { await api("/api/timers/"+encodeURIComponent(button.dataset.cancelTimer),"DELETE"); notice("Timer cancelled."); await refresh(); } catch(err) { notice(err.message,true); }
});
refresh(); setInterval(refresh,2000);
