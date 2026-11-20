"use strict";
const $ = id => document.getElementById(id);
const esc = value => String(value ?? "").replace(/[&<>"']/g,ch=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[ch]));
let states=[],events=[],listening=true,filter="*",stream,refreshing=null;
const dirty=new Set();
function notice(message,error=false){$("notice").textContent=message;$("notice").hidden=!message;$("notice").classList.toggle("error",error);}
async function api(path,method="GET",body){
  const response=await fetch(path,{method,headers:{"Content-Type":"application/json","X-Hass-Sim":"1"},body:body===undefined?undefined:JSON.stringify(body)});
  const result=await response.json();if(!response.ok)throw new Error(result.error||`Request failed (${response.status})`);return result;
}
function objectJSON(text){const value=JSON.parse(text);if(value===null||Array.isArray(value)||typeof value!=="object")throw new Error("Enter a JSON object, such as {\"source\":\"simulator-ui\"}.");return value;}
function renderStates(){
  if(dirty.size||$("entities").contains(document.activeElement))return;
  $("entity-count").textContent=`${states.length} entities`;
  $("entities").innerHTML=states.map(s=>{
    const id=esc(s.entity_id),a=s.attributes||{},domain=s.entity_id.split(".")[0],hebcal=s.entity_id==="hebcal.hebcal",binary=hebcal||["light","switch","input_boolean","binary_sensor","fan"].includes(domain);
    const on=hebcal?"Shabbat ON":a.device_class==="motion"?"Motion":a.device_class==="door"?"Open":"On",off=hebcal?"Shabbat OFF":a.device_class==="motion"?"Clear":a.device_class==="door"?"Closed":"Off";
    return `<article class="entity-card ${s.state==="on"?"is-on":""}" data-entity="${id}"><h3>${esc(a.friendly_name||s.entity_id)}</h3><span class="entity-id">${id}</span><div class="state">${esc(s.state)} <small>${esc(a.unit_of_measurement||"")}</small></div>${binary?`<div class="quick"><button type="button" data-quick="on">${on}</button><button type="button" data-quick="off">${off}</button></div>`:""}${hebcal?'<p class="hint">ON/OFF changes emit <code>hebcal.event</code>. Edit calendar start/end in Attributes when needed.</p>':""}<form class="state-form"><label>State<input name="state" value="${esc(s.state)}" maxlength="255" required ${["sensor","input_number","number"].includes(domain)?'inputmode="decimal"':''}></label>${domain==="light"?`<label>Brightness <output>${esc(a.brightness??180)}</output><input name="brightness" aria-label="Brightness" type="range" min="0" max="255" value="${esc(a.brightness??180)}"></label>`:""}<details><summary>Attributes</summary><label>JSON object<textarea name="attributes" rows="4" spellcheck="false">${esc(JSON.stringify(a,null,2))}</textarea></label></details><div class="actions"><button type="submit">Apply state</button><button type="button" class="secondary" data-discard>Discard</button></div></form></article>`;
  }).join("");
}
function renderEvents(){
  const shown=events.filter(e=>filter==="*"||filter===e.event_type);
  $("event-log").innerHTML=shown.length?shown.slice().reverse().map(e=>`<article class="event"><div class="event-head"><strong>${esc(e.event_type)}</strong><time>${esc(new Date(e.time_fired).toLocaleTimeString())}</time></div><pre>${esc(JSON.stringify(e.data,null,2))}</pre></article>`).join(""):'<p class="empty">No matching events yet. Change an entity or fire an event.</p>';
}
async function refresh(initial=false){
  if(refreshing)return refreshing;
  refreshing=(async()=>{try{const snap=await api("/sim/snapshot");states=snap.states;$("client-count").textContent=`${snap.connections} HA connection${snap.connections===1?"":"s"}`;if(snap.appdgo_url)$("appdgo-link").href=snap.appdgo_url;renderStates();renderBoiler();if(initial){events=snap.events;renderEvents();}}
  catch(err){notice(err.message,true);}finally{refreshing=null;}})();
  return refreshing;
}
function stateOf(id){return states.find(state=>state.entity_id===id);}
function setActiveTab(name){
  const home=name==="home";
  $("tab-home").setAttribute("aria-selected",String(home));$("tab-boiler").setAttribute("aria-selected",String(!home));
  $("home-panel").hidden=!home;$("boiler-panel").hidden=home;
}
function renderBoiler(){
  const mappings=[
    ["sensor.boiler_temperature","boiler-temperature","boiler-temperature-value","°C"],
    ["sensor.solaredge_current_power","boiler-solar","boiler-solar-value"," W"],
    ["input_number.boiler_temp_min","boiler-min","boiler-min-value","°C"],
    ["input_number.boiler_temp_max","boiler-max","boiler-max-value","°C"]
  ];
  for(const [entity,inputId,valueId,unit] of mappings){
    const state=stateOf(entity),input=$(inputId),value=$(valueId);if(!state)continue;
    if(document.activeElement===input)continue;
    input.value=state.state;
    value.textContent=`${state.state}${unit}`;
  }
  const auto=stateOf("input_boolean.boiler_auto_enable");
  if(auto){const enabled=auto.state==="on";$("boiler-auto").textContent=enabled?"Enabled":"Disabled";$("boiler-auto").setAttribute("aria-pressed",String(enabled));}
  const output=stateOf("switch.boiler");if(output){$("boiler-switch-state").textContent=output.state;$("boiler-switch-state").classList.toggle("is-on",output.state==="on");}
  const calendar=stateOf("hebcal.hebcal");
  if(calendar)$("boiler-shabbat-state").textContent=calendar.state;
  const efficiency=stateOf("variable.boiler_eff_power0");if(efficiency)$("boiler-efficiency").textContent=efficiency.state;
}
async function setBoilerState(entity,state){
  await api("/sim/states/"+encodeURIComponent(entity),"POST",{state});
  notice(`${entity} set to ${state}.`);
  await refresh();
}
function startStream(){
  if(stream)stream.close();stream=new EventSource("/sim/events");
  stream.onopen=()=>{$("connection").textContent="● Simulator connected";};
  stream.onerror=()=>{$("connection").textContent="Reconnecting to simulator…";};
  stream.onmessage=message=>{const event=JSON.parse(message.data);if(listening){events.push(event);events=events.slice(-100);renderEvents();}if(event.event_type==="state_changed")refresh();};
}
$("entities").addEventListener("input",event=>{const card=event.target.closest("[data-entity]");if(card)dirty.add(card.dataset.entity);if(event.target.name==="brightness")event.target.previousElementSibling.value=event.target.value;
  if(event.target.name==="attributes"&&card){try{const attrs=objectJSON(event.target.value),range=card.querySelector('[name="brightness"]');if(range&&Number.isInteger(attrs.brightness)&&attrs.brightness>=0&&attrs.brightness<=255){range.value=attrs.brightness;range.previousElementSibling.value=attrs.brightness;}}catch{}}});
$("entities").addEventListener("submit",async event=>{
  event.preventDefault();const form=event.target,card=form.closest("[data-entity]"),id=card.dataset.entity;event.submitter.disabled=true;
  try{const attributes=objectJSON(form.elements.attributes.value);if(form.elements.brightness)attributes.brightness=Number(form.elements.brightness.value);await api("/sim/states/"+encodeURIComponent(id),"POST",{state:form.elements.state.value,attributes});dirty.delete(id);document.activeElement.blur();notice(`${id} updated.`);await refresh();}catch(err){notice(err.message,true);}finally{event.submitter.disabled=false;}
});
$("entities").addEventListener("click",async event=>{
  const button=event.target.closest("button"),card=button?.closest("[data-entity]");if(!card)return;const id=card.dataset.entity;
  if(button.hasAttribute("data-discard")){dirty.delete(id);document.activeElement.blur();await refresh();return;}
  if(!button.hasAttribute("data-quick"))return;button.disabled=true;
  try{await api("/sim/states/"+encodeURIComponent(id),"POST",{state:button.dataset.quick});dirty.delete(id);document.activeElement.blur();notice(`${id} set to ${button.dataset.quick}.`);await refresh();}catch(err){notice(err.message,true);}finally{button.disabled=false;}
});
$("tab-home").addEventListener("click",()=>setActiveTab("home"));
$("tab-boiler").addEventListener("click",()=>setActiveTab("boiler"));
for(const [entity,inputId] of [["sensor.boiler_temperature","boiler-temperature"],["sensor.solaredge_current_power","boiler-solar"],["input_number.boiler_temp_min","boiler-min"],["input_number.boiler_temp_max","boiler-max"]]){
  const input=$(inputId),unit=entity==="sensor.solaredge_current_power"?" W":"°C";
  input.addEventListener("input",()=>$(inputId+"-value").textContent=`${input.value}${unit}`);
  input.addEventListener("change",()=>setBoilerState(entity,input.value).catch(err=>notice(err.message,true)));
}
$("boiler-auto").addEventListener("click",()=>{
  const auto=stateOf("input_boolean.boiler_auto_enable");
  if(auto)setBoilerState(auto.entity_id,auto.state==="on"?"off":"on").catch(err=>notice(err.message,true));
});
$("boiler-panel").addEventListener("click",event=>{
  const button=event.target.closest("[data-boiler-switch]");
  if(button)setBoilerState("switch.boiler",button.dataset.boilerSwitch).catch(err=>notice(err.message,true));
});
$("boiler-shabbat-pre").addEventListener("click",()=>api("/sim/events/hebcal.event","POST",{state:"pre"}).then(()=>notice("Hebcal pre event fired.")).catch(err=>notice(err.message,true)));
$("boiler-shabbat-on").addEventListener("click",()=>setBoilerState("hebcal.hebcal","on").catch(err=>notice(err.message,true)));
$("boiler-shabbat-off").addEventListener("click",async()=>{
  try {
    // A pre event can block the app while the retained calendar is still off.
    if(stateOf("hebcal.hebcal")?.state==="off"){
      await api("/sim/events/hebcal.event","POST",{state:"off",entity_id:"hebcal.hebcal"});
      notice("Hebcal off event fired.");
    } else {
      await setBoilerState("hebcal.hebcal","off");
    }
  } catch(err){notice(err.message,true);}
});
$("add-entity").addEventListener("submit",async event=>{event.preventDefault();event.submitter.disabled=true;try{const id=$("new-entity").value.trim();await api("/sim/states/"+encodeURIComponent(id),"POST",{state:$("new-state").value,attributes:objectJSON($("new-attributes").value)});notice(`${id} saved. Add its ID to the AppDGo watch list to observe it there.`);await refresh();}catch(err){notice(err.message,true);}finally{event.submitter.disabled=false;}});
$("event-form").addEventListener("submit",async event=>{event.preventDefault();event.submitter.disabled=true;try{const type=$("event-type").value.trim();await api("/sim/events/"+encodeURIComponent(type),"POST",objectJSON($("event-data").value));notice(`Event ${type} fired.`);}catch(err){notice(err.message,true);}finally{event.submitter.disabled=false;}});
$("listen-form").addEventListener("submit",event=>{event.preventDefault();filter=$("listen-type").value.trim()||"*";listening=true;$("listen-status").textContent=`Listening to ${filter==="*"?"all events":filter} · latest 100 shown`;renderEvents();});
$("stop-listening").addEventListener("click",()=>{listening=false;$("listen-status").textContent="Listening paused. Start listening to receive new events.";});
$("clear-events").addEventListener("click",()=>{events=[];renderEvents();});
refresh(true).then(startStream);setInterval(refresh,1000);
