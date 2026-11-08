"use strict";
(() => {
  let types=[], instances=[], editing=null, saving=false, loading=false, pagefireRevision=0, pagefireDirty=false, pagefireSaving=false, selectedCounter="";
  const fields=new Map();
  function currentType() { return types.find(type=>type.id===$("instance-type").value); }
  function fieldConfig() {
    const result={};
    for(const [name,control] of fields) { const value=control.read();if(value!==undefined) result[name]=value; }
    return result;
  }
  function updateJSON() {
    try { $("instance-json").value=JSON.stringify(fieldConfig(),null,2); $("instance-use-json").checked=false; updateSaveLabel(); } catch { /* Keep incomplete draft input editable. */ }
  }
  function restartRequired(config) {
    if(!editing) return false;
    const app=snapshot?.apps.find(app=>app.id===editing.id);
    // The backend compares with the active snapshot; a pending revision is
    // conservatively labeled until the next save result returns.
    if(app?.restart_required) return true;
    return currentType().fields.some(field=>field.apply!=="live"&&JSON.stringify(config[field.name])!==JSON.stringify(editing.config[field.name]));
  }
  function updateSaveLabel() {
    try {
      const config=$("instance-use-json").checked?JSON.parse($("instance-json").value):fieldConfig();
      const pending=restartRequired(config);
      $("save-instance").textContent=!editing?"Create and save":pending?"Save configuration":"Save and apply";
      $("instance-apply-help").textContent=pending?"These changes are saved for the next app or service restart. The running configuration stays active.":"Live changes apply after saving and preserve the app's runtime state.";
    } catch { $("save-instance").textContent="Save configuration"; }
  }
  function makeControl(definition,value,path,types,depth=0) {
    if(depth>12) throw new Error("Configuration schema is too deep");
    const type=types[definition.type];
    const node=document.createElement("div");node.className="config-control";
    const title=document.createElement("label");title.textContent=(definition.label||path)+(definition.unit?" ("+definition.unit+")":"");node.append(title);
    const resolved=type?{...definition,type:"object",fields:type.fields,ui:{...type.ui,...definition.ui}}:definition;
    const id="config-field-"+path;
    let read, enabled=true, enable;const childControls=[];
    if(!definition.required&&["object","array"].includes(resolved.type)) {
      enabled=value!==undefined;
      const toggle=document.createElement("label");toggle.className="checkbox-label";
      enable=document.createElement("input");enable.type="checkbox";enable.checked=enabled;enable.setAttribute("aria-label","Enable "+(definition.label||path));toggle.append(enable,document.createTextNode("Enable "+(definition.label||path)));node.append(toggle);
      enable.addEventListener("change",()=>{enabled=enable.checked;disable(false);updateJSON();});
    }
    if(resolved.type==="object") {
      node.classList.add("config-object");
      if(resolved.ui?.widget==="schedule_editor") node.classList.add("schedule-editor");
      const children=new Map();
      for(const child of resolved.fields||[]) {const control=makeControl(child,value?.[child.name]??child.default,path+"-"+child.name,types,depth+1);children.set(child.name,control);childControls.push(control);node.append(control.node);}
      read=()=>{const result={};for(const [name,control] of children){const v=control.read();if(v!==undefined)result[name]=v;}return result;};
    } else if(resolved.type==="array") {
      node.classList.add("config-array");const rows=document.createElement("div");node.append(rows);const controls=[];
      const addRow=value=>{
        const row=document.createElement("div");row.className="config-array-row";
        const control=makeControl({...resolved.items,required:true,label:"Rule "+(controls.length+1)},value,path+"-"+nextControlID++,types,depth+1);
        const remove=document.createElement("button");remove.type="button";remove.textContent="Remove";
        remove.addEventListener("click",()=>{controls.splice(controls.indexOf(control),1);row.remove();updateJSON();});
        row.append(control.node,remove);controls.push(control);childControls.push(control);rows.append(row);
      };
      for(const item of value||[]) addRow(item);
      const add=document.createElement("button");add.type="button";add.textContent=resolved.ui?.widget==="schedule_editor"?"Add rule":"Add item";
      if(path.endsWith("rules")) add.textContent="Add rule";
      add.addEventListener("click",()=>{if(resolved.max_items&&controls.length>=resolved.max_items)return;addRow(undefined);updateJSON();});node.append(add);
      read=()=>controls.map(control=>control.read());
    } else {
      let input;
      if(resolved.type==="select"||resolved.ui?.widget==="weekday_picker") {
        input=document.createElement("select");
        const choices=resolved.ui?.widget==="weekday_picker"?["Event template","Sunday","Monday","Tuesday","Wednesday","Thursday","Friday","Saturday"]:resolved.options;
        if(!resolved.required&&resolved.type==="select") {const option=document.createElement("option");option.value="";option.textContent="Choose…";input.append(option);}
        choices.forEach((choice,i)=>{const option=document.createElement("option");option.value=resolved.ui?.widget==="weekday_picker"?i:choice;option.textContent=choice;input.append(option);});
      } else if(["entity_list","json"].includes(resolved.type)) {input=document.createElement("textarea");input.rows=3;}
      else {input=document.createElement("input");input.type=resolved.type==="boolean"?"checkbox":["number","integer"].includes(resolved.type)?"number":resolved.type==="time"?"time":"text";}
      input.id=id;title.htmlFor=id;input.setAttribute("aria-label",resolved.label||path);
      input.required=!!resolved.required&&resolved.type!=="boolean";
      if(resolved.min!==undefined)input.min=resolved.min;if(resolved.max!==undefined)input.max=resolved.max;
      if(["number","time"].includes(input.type)) input.step=input.type==="time"?"1":resolved.type==="integer"?"1":"any";
      if(resolved.type==="boolean") input.checked=!!value;
      else input.value=resolved.type==="entity_list"?(value||[]).join("\n"):resolved.type==="json"?JSON.stringify(value??{},null,2):value??"";
      if(resolved.type==="entity") {
        const list=document.createElement("datalist");list.id=id+"-options";input.setAttribute("list",list.id);
        for(const entity of snapshot?.entities||[]) {const entityID=entity.entity_id;const domains=resolved.ui?.domains;if(domains?.length&&!domains.includes(entityID.split(".")[0]))continue;const option=document.createElement("option");option.value=entityID;list.append(option);}node.append(list);
      }
      if(resolved.type==="entity_list"&&resolved.ui?.widget==="entity_multi_picker") {
        const picker=document.createElement("input"),options=document.createElement("datalist"),add=document.createElement("button");
        picker.placeholder="Select or enter an entity";picker.setAttribute("aria-label","Add "+resolved.label);options.id=id+"-options";picker.setAttribute("list",options.id);
        for(const entity of snapshot?.entities||[]) {const entityID=entity.entity_id;const domains=resolved.ui?.domains;if(domains?.length&&!domains.includes(entityID.split(".")[0]))continue;const option=document.createElement("option");option.value=entityID;options.append(option);}
        add.type="button";add.textContent="Add entity";add.addEventListener("click",()=>{const entity=picker.value.trim();if(!entity)return;const values=input.value.split(/\n|,/).map(s=>s.trim()).filter(Boolean);if(!values.includes(entity))values.push(entity);input.value=values.join("\n");picker.value="";updateJSON();});node.append(picker,options,add);
      }
      if(resolved.ui?.widget==="slider") {
        const slider=document.createElement("input");slider.type="range";slider.id=id+"-slider";slider.min=resolved.min;slider.max=resolved.max;slider.step=resolved.ui.step??(resolved.type==="integer"?1:"any");slider.value=input.value;slider.setAttribute("aria-label",resolved.label+" slider");
        slider.addEventListener("input",()=>{input.value=slider.value;updateJSON();});input.addEventListener("input",()=>{slider.value=input.value;});node.append(slider);
      }
      input.addEventListener("input",updateJSON);node.append(input);
      read=()=>{
        const v=input.value;
        if(!resolved.required&&v===""&&resolved.type!=="boolean")return undefined;
        if(resolved.type==="boolean")return input.checked;
        if(resolved.type==="entity_list")return v.split(/\n|,/).map(s=>s.trim()).filter(Boolean);
        if(["number","integer"].includes(resolved.type)) {if(v==="")throw new Error((resolved.label||path)+" is required");return Number(v);}
        if(resolved.type==="json")return JSON.parse(v);
        return v;
      };
    }
    const help=document.createElement("small");help.className="field-help";help.textContent=definition.help||"";
    if(definition.apply==="restart")help.textContent+=" Requires app restart.";node.append(help);
    const readValue=read;
    const disable=disabled=>{node.querySelectorAll("input,select,textarea,button").forEach(input=>input.disabled=disabled||(input!==enable&&!enabled));for(const child of childControls)child.disable(disabled||!enabled);};
    disable(false);
    return {node,read:()=>enabled?readValue():undefined,disable};
  }
  let nextControlID=0;
  function buildFields(config={}) {
    const type=currentType();if(!type)return;
    $("type-description").textContent=type.description;$("config-description").textContent=type.config_description;
    $("instance-fields").replaceChildren();fields.clear();const groups=new Map();
    for(const definition of type.fields) {
      let parent=$("instance-fields");const group=definition.ui?.group;
      if(group) {if(!groups.has(group)){const section=document.createElement("fieldset"),legend=document.createElement("legend");legend.textContent=group;section.append(legend);groups.set(group,section);parent.append(section);}parent=groups.get(group);}
      const control=makeControl(definition,config[definition.name]??definition.default,definition.name,type.types||{});fields.set(definition.name,control);parent.append(control.node);
    }
    updateJSON();
  }
  function openEditor(typeID,instance=null) {
    editing=instance;
    $("instance-type").value=typeID;$("instance-type").disabled=!!instance;
    $("instance-id").value=instance?.id||"";$("instance-id").disabled=!!instance;
    $("instance-name").value=instance?.name||types.find(type=>type.id===typeID)?.name||"";
    $("instance-enabled").checked=instance?.enabled??true;$("instance-use-json").checked=false;
    $("instance-editor-title").textContent=instance?"Edit instance":"Create instance";
    buildFields(instance?.config||{});
    $("instance-editor").hidden=false;$("instance-editor").scrollIntoView({block:"start"});
  }
  window.renderAppInstances=apps=>{
    $("app-list").innerHTML=apps.length?apps.map(app=>{
      const managed=instances.find(instance=>instance.id===app.id);
      const state=app.error||(!app.enabled?"Disabled":app.ready?"Ready":({suspended:"Suspended · Home Assistant disconnected",waiting_inputs:"Waiting for usable inputs",initializing:"Initializing",waiting_subscriptions:"Waiting for event subscriptions",failed:"Initialization failed"}[app.phase]||"Waiting for Home Assistant and inputs"));
      const revisions=managed?` · Saved ${app.revision} / Applied ${app.applied_revision}${app.restart_required?" · Restart required":""}`:"";
      return `<div class="list-row"><div><strong>${esc(app.title||app.id)}</strong><small>${esc(app.id)} · ${esc(state)}${esc(revisions)}</small></div><div class="app-actions">${app.url?`<a class="primary-button" href="${esc(app.url)}">Open app</a>`:""}<button data-counter-app="${esc(app.id)}" ${!app.enabled?"disabled":""}>Counters</button>${managed?`<button data-edit-instance="${esc(app.id)}" ${app.config_pending?"disabled":""}>Edit</button><button data-restart-instance="${esc(app.id)}" ${!app.enabled||app.config_pending?"disabled":""}>Restart this app</button><button data-toggle-instance="${esc(app.id)}">${managed.enabled?"Disable":"Enable"}</button><button class="danger-button" data-delete-instance="${esc(app.id)}">Delete</button>`:""}</div></div>`;
    }).join(""):'<p class="field-help">Choose an app type above to create your first instance.</p>';
  };
  async function refreshCounters() {
    if(!selectedCounter) return;
    const id=selectedCounter;
    const payload=await api("/api/apps/"+encodeURIComponent(id)+"/counters?meta=1&zero=1");
    if(selectedCounter!==id) return;
    const app=payload[id];
    $("counter-rows").innerHTML=Object.entries(app?.values||{}).flatMap(([db,values])=>Object.entries(values).map(([name,value])=>{
      const rec=app.meta?.[db]?.meta?.find(rec=>rec.name===name);
      return `<tr><td>${esc(db+"."+name)}</td><td>${esc(value)}</td><td>${esc(rec?.help||"")}</td></tr>`;
    })).join("");
  }
  async function refreshPlatform() {
    if(loading) return;loading=true;
    try {
      const [newTypes,newInstances,pf]=await Promise.all([api("/api/app-types"),api("/api/app-instances"),api("/api/settings/pagefire")]);
      const catalogueChanged=JSON.stringify(newTypes)!==JSON.stringify(types);types=newTypes;instances=newInstances;
      if(catalogueChanged) {
        $("app-type-list").innerHTML=types.map(type=>`<div class="list-row"><div class="app-type-description"><strong>${esc(type.name)}</strong><small>${esc(type.description)}</small></div><button data-create-type="${esc(type.id)}">Create instance</button></div>`).join("")||'<p class="field-help">No app types are registered in this service.</p>';
        $("instance-type").replaceChildren();for(const type of types) { const option=document.createElement("option");option.value=type.id;option.textContent=type.name;$("instance-type").append(option); }
      }
      if(!pagefireDirty&&!pagefireSaving) {pagefireRevision=pf.revision;$("pagefire-url").value=pf.url;$("pagefire-enabled").checked=pf.enabled;}
      $("pagefire-key").placeholder=pf.key_configured?"Saved key · enter only to replace":"Enter ingestion key";
      $("test-pagefire").disabled=pagefireDirty||pagefireSaving||!pf.enabled||!pf.key_configured;
      if(snapshot) window.renderAppInstances(snapshot.apps);
      if(selectedCounter&&!snapshot?.apps.some(app=>app.id===selectedCounter&&app.enabled)) {selectedCounter="";$("counter-panel").hidden=true;}
      await refreshCounters();
    } catch(error) { notice(error.message,true); } finally { loading=false; }
  }
  $("app-type-list").addEventListener("click",event=>{const button=event.target.closest("[data-create-type]");if(button) openEditor(button.dataset.createType);});
  $("instance-type").addEventListener("change",()=>buildFields());
  $("close-instance-editor").addEventListener("click",()=>{$("instance-editor").hidden=true;});
  $("instance-json").addEventListener("input",()=>{$("instance-use-json").checked=true;for(const control of fields.values()) control.disable(true);updateSaveLabel();});
  $("instance-use-json").addEventListener("change",()=>{for(const control of fields.values()) control.disable($("instance-use-json").checked);updateSaveLabel();});
  $("instance-form").addEventListener("submit",async event=>{
    event.preventDefault();if(saving) return;saving=true;for(const element of $("instance-form").elements) element.disabled=true;
    try {
      const config=$("instance-use-json").checked?JSON.parse($("instance-json").value):fieldConfig();
      const input={id:$("instance-id").value.trim(),name:$("instance-name").value.trim(),type:$("instance-type").value,enabled:$("instance-enabled").checked,expected_revision:editing?.revision||0,schema_version:currentType().schema_version,config};
      const path="/api/app-instances"+(editing?"/"+encodeURIComponent(editing.id):"");
      const operation=await command(path,editing?"PUT":"POST",input);
      if(operation.status==="pending") throw new Error("Save is still pending. Check recent activity before editing again.");
      $("instance-editor").hidden=true;notice(!input.enabled?"Configuration saved.":operation.result?.restart_required?"Configuration saved. Restart this app to apply it.":"Configuration saved and applied.");await refresh();await refreshPlatform();
    } catch(error) { notice(error.message,true); } finally { saving=false;for(const element of $("instance-form").elements) element.disabled=false;$("instance-id").disabled=$("instance-type").disabled=!!editing;for(const control of fields.values()) control.disable($("instance-use-json").checked);updateSaveLabel(); }
  });
  $("app-list").addEventListener("click",async event=>{
    const button=event.target.closest("button");if(!button) return;
    const id=button.dataset.editInstance||button.dataset.toggleInstance||button.dataset.deleteInstance||button.dataset.counterApp||button.dataset.restartInstance;
    const instance=instances.find(instance=>instance.id===id);
    if(button.dataset.editInstance) {openEditor(instance.type,instance);return;}
    button.disabled=true;
    try {
      if(button.dataset.counterApp) {selectedCounter=id;$("counter-title").textContent="Debug counters · "+id;$("counter-rows").replaceChildren();$("counter-panel").hidden=false;$("counter-panel").scrollIntoView({block:"nearest"});await refreshCounters();return;}
      if(button.dataset.restartInstance) {const op=await command("/api/app-instances/"+encodeURIComponent(id)+"/restart","POST",{expected_revision:instance.revision});if(op.status==="pending")throw new Error("Restart is still pending.");}
      else if(button.dataset.deleteInstance) {if(!confirm("Delete this instance and cancel its running timers?")) return;await command("/api/app-instances/"+encodeURIComponent(id)+"?expected_revision="+instance.revision,"DELETE");}
      else if(button.dataset.toggleInstance) await command("/api/app-instances/"+encodeURIComponent(id),"PUT",{...instance,enabled:!instance.enabled,expected_revision:instance.revision,revision:undefined});
      await refresh();await refreshPlatform();notice(button.dataset.restartInstance?"App restarted. Input readiness is shown in its status.":"App configuration saved.");
    } catch(error) {notice(error.message,true);} finally {button.disabled=false;}
  });
  $("close-counters").addEventListener("click",()=>{selectedCounter="";$("counter-panel").hidden=true;});
  $("pagefire-form").addEventListener("input",()=>{pagefireDirty=true;$("test-pagefire").disabled=true;});
  $("pagefire-form").addEventListener("submit",async event=>{
    event.preventDefault();if(pagefireSaving) return;pagefireSaving=true;for(const element of $("pagefire-form").elements) element.disabled=true;
    try {
      const input={expected_revision:pagefireRevision,url:$("pagefire-url").value,enabled:$("pagefire-enabled").checked};
      if($("pagefire-key").value) input.ingestion_key=$("pagefire-key").value;
      const operation=await command("/api/settings/pagefire","PUT",input);
      if(operation.status==="pending") throw new Error("Save is still pending. Check recent activity before editing again.");
      pagefireDirty=false;$("pagefire-key").value="";notice("Notification settings saved.");
    } catch(error) {notice(error.message,true);} finally {pagefireSaving=false;for(const element of $("pagefire-form").elements) element.disabled=false;await refreshPlatform();}
  });
  $("test-pagefire").addEventListener("click",async()=>{
    $("test-pagefire").disabled=true;
    try {await command("/api/settings/pagefire/test");notice("PageFire accepted the test notification.");} catch(error) {notice(error.message,true);}finally{await refreshPlatform();}
  });
  refreshPlatform();setInterval(refreshPlatform,2000);
})();
