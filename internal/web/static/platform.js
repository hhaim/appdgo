"use strict";
(() => {
  let types=[], instances=[], editing=null, saving=false, loading=false, pagefireRevision=0, pagefireDirty=false, pagefireSaving=false, selectedCounter="", selectedType="", fullSettings=false, instanceDirty=false, lastInstanceRows="", sliderRanges={}, generatedID="";
  let initialTags=[];
  const initialQuery=new URLSearchParams(location.search);
  let requestedInstance=initialQuery.get("view")==="apps"?initialQuery.get("instance"):null;
  const fields=new Map();
  function currentType() { return types.find(type=>type.id===$("instance-type").value); }
  function fieldSection(field,type) {
    return field.ui?.section||type.types?.[field.type]?.ui?.section||(["entity","entity_list"].includes(field.type)?"fixed":field.apply==="live"?"tunable":"fixed");
  }
  function argumentRows(definitions,type,path="",section="",apply="restart",depth=0) {
    if(depth>12) return "";
    return definitions.map(field=>{
      const name=path?path+"."+field.name:field.name, area=section||fieldSection(field,type), policy=field.apply||apply;
      const constraints=[field.required?"Required":"Optional",field.unit,field.min!==undefined?(field.ui?.widget==="slider"?"Default min: ":"Min: ")+field.min:"",field.max!==undefined?(field.ui?.widget==="slider"?"Default max: ":"Max: ")+field.max:"",field.min_items?"Min items: "+field.min_items:"",field.max_items?"Max items: "+field.max_items:"",field.options?.length?"Options: "+field.options.join(", "):"",field.ui?.domains?.length?"Domains: "+field.ui.domains.join(", "):"",field.default!==undefined?"Default: "+JSON.stringify(field.default):""].filter(Boolean).join(" · ");
      const children=field.fields||type.types?.[field.type]?.fields||[];
      const row=`<tr><td><strong>${esc(field.label)}</strong><code class="argument-name">${esc(name)}</code><small>${esc(field.type)} · ${esc(field.ui?.widget||(field.type==="boolean"?"toggle":field.type==="select"?"dropdown":["integer","number"].includes(field.type)?"number input":field.type==="string"?"text input":"field"))}</small></td><td>${esc(field.help)}<small>${esc(constraints)}</small></td><td><span class="state-badge">${area==="tunable"?"Tunable":"Fixed"}</span><small>${policy==="live"?"Applies live":"Requires restart"}</small></td></tr>`;
      return row+argumentRows(children,type,name,area,policy,depth+1)+(field.items?argumentRows([{...field.items,name:"[]",label:"Item",help:field.items.help||"Array item"}],type,name,area,policy,depth+1):"");
    }).join("");
  }
  function tagsHTML(tags=[]) { return tags.map(tag=>`<span class="instance-tag">${esc(tag)}</span>`).join(" ")||'<span class="muted">—</span>'; }
  function renderTypeDetail() {
    const type=types.find(type=>type.id===selectedType);
    $("app-type-detail").hidden=!type;$("app-type-selection-help").hidden=!!type;
    if(!type)return;
    $("app-type-detail-title").textContent=type.name;
    $("app-type-detail-description").textContent=type.description;
    $("app-type-fields").innerHTML=`<p class="field-help">${esc(type.config_description)}</p><p class="field-help">Descriptions, field types, limits and defaults are defined by the app. Change values on an instance.</p>`+["tunable","fixed"].map(section=>{
      const definitions=type.fields.filter(field=>fieldSection(field,type)===section);
      return `<section><h3>${section==="tunable"?"Tunables":"Fixed fields"}</h3>${definitions.length?`<div class="table-scroll"><table class="data-table argument-table"><thead><tr><th>Field / type</th><th>Meaning, limits and default</th><th>Behavior</th></tr></thead><tbody>${argumentRows(definitions,type)}</tbody></table></div>`:'<p class="field-help">No fields in this section.</p>'}</section>`;
    }).join("");
  }
  function renderCatalogue() {
    const filtered=types.filter(type=>matchesSearch($("app-type-search").value,[type.id,type.name,type.description,...(type.tags||[])]));
    if(!filtered.some(type=>type.id===selectedType))selectedType="";
    $("app-type-count").textContent=`${filtered.length} of ${types.length} app types`;
    $("app-type-list").innerHTML=filtered.map(type=>`<tr data-select-type="${esc(type.id)}" tabindex="0" aria-selected="${type.id===selectedType}" class="${type.id===selectedType?"selected":""}"><td><button type="button" class="row-name" data-select-type="${esc(type.id)}">${esc(type.name)}</button><small>${esc(type.id)}</small></td><td>${esc(type.description)}</td><td>${tagsHTML(type.tags)}</td></tr>`).join("")||'<tr><td colspan="3" class="empty-state">No app types match your search.</td></tr>';
    renderTypeDetail();
  }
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
    if(!currentType()) {$("save-instance").disabled=true;$("instance-apply-help").textContent="Choose an app type to configure its arguments.";return;}
    $("save-instance").disabled=saving;
    try {
      const config=$("instance-use-json").checked?JSON.parse($("instance-json").value):fieldConfig(),pending=restartRequired(config);
      AppDGoIcons.set($("save-instance"),editing?"save":"plus",!editing?"Create and save instance":pending?"Save configuration":"Save and apply");
      $("instance-apply-help").textContent=pending?"These changes are saved for the next app or service restart. The running configuration stays active.":"Live changes apply after saving and preserve the app's runtime state.";
    } catch {AppDGoIcons.set($("save-instance"),editing?"save":"plus",editing?"Save configuration":"Create and save instance");}
  }
  function formFeedback(message,error=false){const box=$("instance-form-feedback");box.textContent=message;box.hidden=!message;box.classList.toggle("error",error);box.setAttribute("role",error?"alert":"status");if(error){box.focus({preventScroll:true});box.scrollIntoView({block:"nearest"});}}
  function unusedID(typeID){const base=typeID.slice(0,58).replace(/[-_]+$/,"")||"app";let i=1;while(instances.some(instance=>instance.id===base+"-"+i))i++;return base+"-"+i;}
  function macSwitch(input) {
    input.className="ios-switch";input.setAttribute("role","switch");
    const wrap=document.createElement("span"),track=document.createElement("span");wrap.className="mac-switch";track.className="switch-track";track.setAttribute("aria-hidden","true");wrap.append(input,track);return wrap;
  }
  function makeWeeklySchedule(value,path) {
    const node=document.createElement("div");node.className="weekly-builder";
    const entries=[],days=["Sunday","Monday","Tuesday","Wednesday","Thursday","Friday","Saturday"],containers=[];
    const options=document.createElement("details"),summary=document.createElement("summary");summary.textContent="Schedule options";options.append(summary);
    const skipLabel=document.createElement("label"),skip=document.createElement("input");skip.type="checkbox";skip.className="ios-switch";skip.setAttribute("role","switch");skip.checked=!!value?.disable_startup;skipLabel.className="checkbox-label";skipLabel.append(macSwitch(skip),document.createTextNode("Skip startup reconciliation"));
    const eventLabel=document.createElement("label"),eventInput=document.createElement("input");eventLabel.textContent="Calendar event";eventInput.value=value?.event_type||"hebcal.event";eventLabel.append(eventInput);options.append(skipLabel,eventLabel);
    const preset=document.createElement("div");preset.className="schedule-preset";
    const group=document.createElement("select"),bulkStart=document.createElement("input"),bulkDuration=document.createElement("input"),bulkMode=document.createElement("input"),apply=document.createElement("button");
    for(const [key,text] of [["all","All days"],["except_shabbat","All days except Shabbat (Sun–Fri)"],["workweek","Sunday–Thursday"],["weekend","Friday–Saturday"]]){const option=document.createElement("option");option.value=key;option.textContent=text;group.append(option);}
    bulkStart.type="time";bulkStart.step="1";bulkStart.value="08:00";bulkDuration.type="number";bulkDuration.min=1/60;bulkDuration.max=10080-1/60;bulkDuration.step="any";bulkDuration.value="60";bulkMode.value="default";
    const presetLabel=(text,control)=>{const label=document.createElement("label");label.textContent=text;control.setAttribute("aria-label","Common window "+text);label.append(control);return label;};
    apply.type="button";AppDGoIcons.set(apply,"plus","Add window to selected days");
    const presetHelp=document.createElement("p");presetHelp.className="field-help";presetHelp.textContent="Add the same window to a group of start days. Existing windows stay in place; overnight durations can extend into the next day.";
    apply.addEventListener("click",()=>{
      try {
        const rules=ScheduleWindows.presetRules(group.value,bulkStart.value,Number(bulkDuration.value),bulkMode.value);
        const existing=new Set(entries.map(entry=>JSON.stringify(entry.read())));
        const added=rules.filter(rule=>!existing.has(JSON.stringify(rule)));
        if(entries.length+added.length>64)throw new Error("A schedule supports at most 64 windows.");
        for(const rule of added)addWindow(ScheduleWindows.fromRule(rule));
        updateJSON();
      }catch(error){notice(error.message,true);}
    });
    preset.append(presetLabel("Days",group),presetLabel("Start time",bulkStart),presetLabel("Duration (minutes)",bulkDuration),presetLabel("Value / mode",bulkMode),apply,presetHelp);node.append(preset);
    for(let day=1;day<=7;day++) {
      const section=document.createElement("section"),heading=document.createElement("div"),title=document.createElement("strong"),add=document.createElement("button"),rows=document.createElement("div");
      section.className="schedule-day";heading.className="schedule-day-heading";title.textContent=days[day-1];add.type="button";add.textContent="+ Add window";AppDGoIcons.set(add,"plus","Add "+days[day-1]+" window");
      add.addEventListener("click",()=>{if(entries.length>=64){notice("A schedule supports at most 64 windows.",true);return;}addWindow({day,start:"08:00",duration:60,mode:"default"});updateJSON();});
      heading.append(title,add);section.append(heading,rows);node.append(section);containers[day]=rows;
    }
    function addWindow(window) {
      const row=document.createElement("div");row.className="schedule-window";
      const start=document.createElement("input"),duration=document.createElement("input"),mode=document.createElement("input"),end=document.createElement("small"),remove=document.createElement("button");
      const label=(text,input)=>{const label=document.createElement("label");label.textContent=text;input.setAttribute("aria-label",days[window.day-1]+" "+text);label.append(input);return label;};
      start.type="time";start.step="1";start.value=window.start;start.required=true;
      duration.type="number";duration.min=1/60;duration.max=10080-1/60;duration.step="any";duration.value=window.duration;duration.required=true;
      mode.type="text";mode.value=window.mode;mode.title="String value passed to the app as the schedule mode.";
      const read=()=>ScheduleWindows.toRule(window.day,start.value,Number(duration.value),mode.value);
      const updateEnd=()=>{try{const rule=read();end.textContent="Ends "+days[rule.end.d-1]+" at "+rule.end.t;}catch(error){end.textContent=error.message;}};
      remove.type="button";AppDGoIcons.set(remove,"trash","Remove item");AppDGoIcons.set(remove,"trash","Remove "+days[window.day-1]+" window");
      const entry={read};entries.push(entry);
      remove.addEventListener("click",()=>{entries.splice(entries.indexOf(entry),1);row.remove();updateJSON();});
      row.append(label("Start time",start),label("Duration (minutes)",duration),label("Value / mode",mode),remove,end);containers[window.day].append(row);
      row.addEventListener("input",updateEnd);updateEnd();
    }
    for(const rule of value?.rules||[]) {
      if(rule.start.d===0)entries.push({read:()=>rule});
      else addWindow(ScheduleWindows.fromRule(rule));
    }
    const calendars=entries.filter(entry=>entry.read().start.d===0).length;
    if(calendars){const help=document.createElement("p");help.className="field-help";help.textContent=`${calendars} calendar window(s) are preserved in their existing priority order. Use Configuration JSON to edit them.`;node.append(help);}
    node.append(options);
    node.addEventListener("input",updateJSON);
    return {node,read:()=>{if(!entries.length)throw new Error("Add at least one weekly schedule window.");return {disable_startup:skip.checked,event_type:eventInput.value,rules:entries.map(entry=>entry.read())};},disable:disabled=>node.querySelectorAll("input,select,button").forEach(input=>input.disabled=disabled)};
  }
  function makeControl(definition,value,path,types,depth=0,fieldPath=path) {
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
      enable=document.createElement("input");enable.type="checkbox";enable.checked=enabled;enable.setAttribute("aria-label","Enable "+(definition.label||path));toggle.append(macSwitch(enable),document.createTextNode("Enable "+(definition.label||path)));node.append(toggle);
      enable.addEventListener("change",()=>{enabled=enable.checked;disable(false);updateJSON();});
    }
    if(definition.type==="Schedule@1"&&resolved.ui?.widget==="weekly_schedule") {
      const control=makeWeeklySchedule(value,path);node.append(control.node);childControls.push(control);read=control.read;
    } else if(resolved.type==="object") {
      node.classList.add("config-object");
      if(resolved.ui?.widget==="schedule_editor") node.classList.add("schedule-editor");
      const children=new Map();
      for(const child of resolved.fields||[]) {const control=makeControl(child,value?.[child.name]??child.default,path+"-"+child.name,types,depth+1,fieldPath+"."+child.name);children.set(child.name,control);childControls.push(control);node.append(control.node);}
      read=()=>{const result={};for(const [name,control] of children){const v=control.read();if(v!==undefined)result[name]=v;}return result;};
    } else if(resolved.type==="array") {
      node.classList.add("config-array");const rows=document.createElement("div");node.append(rows);const controls=[];
      const addRow=value=>{
        const row=document.createElement("div");row.className="config-array-row";
        const control=makeControl({...resolved.items,required:true,label:"Rule "+(controls.length+1)},value,path+"-"+nextControlID++,types,depth+1,fieldPath+"[]");
        const remove=document.createElement("button");remove.type="button";AppDGoIcons.set(remove,"trash","Remove item");
        remove.addEventListener("click",()=>{controls.splice(controls.indexOf(control),1);row.remove();updateJSON();});
        row.append(control.node,remove);controls.push(control);childControls.push(control);rows.append(row);
      };
      for(const item of value||[]) addRow(item);
      const add=document.createElement("button");add.type="button";add.textContent=resolved.ui?.widget==="schedule_editor"?"Add rule":"Add item";
      if(path.endsWith("rules")) add.textContent="Add rule";AppDGoIcons.set(add,"plus",add.textContent);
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
      if(resolved.ui?.widget!=="slider"){if(resolved.min!==undefined)input.min=resolved.min;if(resolved.max!==undefined)input.max=resolved.max;}
      if(["number","time"].includes(input.type)) input.step=input.type==="time"?"1":resolved.ui?.step??(resolved.type==="integer"?"1":"any");
      if(resolved.type==="boolean") input.checked=!!value;
      else input.value=resolved.type==="entity_list"?(value||[]).join("\n"):resolved.type==="json"?JSON.stringify(value??{},null,2):value??"";
      if(resolved.type==="entity") {
        const picker=document.createElement("select"),help=document.createElement("small"),manage=document.createElement("button");
        picker.id=id+"-picker";picker.dataset.entityPicker="true";picker.setAttribute("aria-label","Choose "+resolved.label+" from tracked entities");
        help.className="field-help entity-picker-help";manage.type="button";manage.className="entity-manage";AppDGoIcons.set(manage,"settings","Manage tracked entities");
        manage.addEventListener("click",()=>{showView("entities");$("entity-id").focus();});
        let signature="";
        picker.refreshEntities=()=>{
          const entities=[...new Map((snapshot?.entities||[]).filter(entity=>!resolved.ui?.domains?.length||resolved.ui.domains.includes(entity.entity_id.split(".")[0])).map(entity=>[entity.entity_id,entity])).values()].sort((a,b)=>a.entity_id.localeCompare(b.entity_id));
          const next=JSON.stringify(entities.map(entity=>[entity.entity_id,entity.name]));
          if(signature!==next||!picker.options.length){
            signature=next;picker.replaceChildren();const placeholder=document.createElement("option");placeholder.value="";placeholder.textContent=entities.length?"Choose one tracked entity…":"No tracked entities yet";picker.append(placeholder);
            for(const entity of entities){const option=document.createElement("option");option.value=entity.entity_id;option.textContent=entity.name?entity.name+" · "+entity.entity_id:entity.entity_id;picker.append(option);}
          }
          picker.value=entities.some(entity=>entity.entity_id===input.value)?input.value:"";
          help.textContent=entities.length?"Choose one entity, or enter its ID below. A new choice replaces the previous one.":"Track an existing Home Assistant entity on the Entities page first, or enter one ID below.";
        };
        // Commit before the input event bubbles to the form and refreshes picker choices.
        const chooseEntity=()=>{if(!picker.value||input.value===picker.value)return;input.value=picker.value;input.dispatchEvent(new Event("input",{bubbles:true}));};
        picker.addEventListener("input",chooseEntity);picker.addEventListener("change",chooseEntity);
        input.addEventListener("input",()=>{picker.value=[...picker.options].some(option=>option.value===input.value)?input.value:"";});
        picker.refreshEntities();node.append(picker,help,manage);
      }
      if(resolved.type==="entity_list"&&resolved.ui?.widget==="entity_multi_picker") {
        const picker=document.createElement("input"),options=document.createElement("datalist"),add=document.createElement("button");
        picker.placeholder="Select or enter an entity";picker.setAttribute("aria-label","Add "+resolved.label);options.id=id+"-options";picker.setAttribute("list",options.id);
        for(const entity of snapshot?.entities||[]) {const entityID=entity.entity_id;const domains=resolved.ui?.domains;if(domains?.length&&!domains.includes(entityID.split(".")[0]))continue;const option=document.createElement("option");option.value=entityID;options.append(option);}
        add.type="button";AppDGoIcons.set(add,"plus","Add entity to list");add.addEventListener("click",()=>{const entity=picker.value.trim();if(!entity)return;const values=input.value.split(/\n|,/).map(s=>s.trim()).filter(Boolean);if(!values.includes(entity))values.push(entity);input.value=values.join("\n");picker.value="";updateJSON();});node.append(picker,options,add);
      }
      if(resolved.ui?.widget==="slider") {
        node.classList.add("slider-control");
        const preferred=sliderRanges[fieldPath]||{min:resolved.min,max:resolved.max};
        const slider=document.createElement("input");slider.type="range";slider.id=id+"-slider";slider.min=preferred.min;slider.max=preferred.max;slider.step=resolved.ui.step??(resolved.type==="integer"?1:"any");slider.value=input.value;slider.setAttribute("aria-label",resolved.label+" slider");
        const rangeEditor=document.createElement("div"),min=document.createElement("input"),max=document.createElement("input");rangeEditor.className="slider-range-editor";rangeEditor.hidden=true;
        const rangeLabel=(text,control)=>{const label=document.createElement("label");label.textContent=text;control.setAttribute("aria-label",resolved.label+" "+text);label.append(control);return label;};
        for(const control of [min,max]){control.type="number";control.step="any";}
        min.id=id+"-min";max.id=id+"-max";min.value=preferred.min;max.value=preferred.max;
        const limits=document.createElement("small");limits.className="field-help";limits.textContent="Minimum must be less than maximum. Saved for this instance.";
        const rangeError=document.createElement("small");rangeError.id=id+"-range-error";rangeError.className="field-error";rangeError.setAttribute("aria-live","polite");rangeError.hidden=true;
        limits.id=id+"-range-limits";for(const control of [min,max,input])control.setAttribute("aria-describedby",limits.id+" "+rangeError.id);
        rangeEditor.append(rangeLabel("Slider min",min),rangeLabel("Slider max",max),limits,rangeError);
        const applyRange=()=>{
          for(const control of [min,max,input]){control.setCustomValidity("");control.removeAttribute("aria-invalid");}
          rangeError.hidden=true;rangeError.textContent="";
          const low=Number(min.value),high=Number(max.value);
          const error=SliderRangeValidation.validate({min:min.value,max:max.value,value:input.value,definition:resolved});
          if(error){const control={min,max,value:input}[error.field];control.setCustomValidity(error.message);control.setAttribute("aria-invalid","true");rangeError.textContent=error.message;rangeError.hidden=false;return;}
          sliderRanges[fieldPath]={min:low,max:high};
          if(low===resolved.min&&high===resolved.max)delete sliderRanges[fieldPath];
          slider.min=low;slider.max=high;slider.value=input.value;
        };
        min.addEventListener("input",applyRange);max.addEventListener("input",applyRange);input.addEventListener("input",applyRange);
        slider.addEventListener("input",()=>{input.value=resolved.type==="integer"?Math.round(Number(slider.value)):slider.value;applyRange();updateJSON();});
        node.append(slider,rangeEditor);applyRange();
      }
      input.addEventListener("input",updateJSON);
      if(resolved.type==="boolean") {
        input.className="ios-switch";input.setAttribute("role","switch");const line=document.createElement("div"),state=document.createElement("span");line.className="toggle-control";const update=()=>state.textContent=input.checked?"On":"Off";input.addEventListener("input",update);update();line.append(macSwitch(input),state);node.append(line);
      } else node.append(input);
      if(definition.default!==undefined) {
        const reset=document.createElement("button");reset.type="button";reset.className="reset-default";reset.textContent="Reset to default";AppDGoIcons.set(reset,"restart","Reset "+(definition.label||path)+" to default");
        reset.addEventListener("click",()=>{if(resolved.type==="boolean"){input.checked=!!definition.default;input.dispatchEvent(new Event("input",{bubbles:true}));}else {input.value=resolved.type==="entity_list"?definition.default.join("\n"):resolved.type==="json"?JSON.stringify(definition.default):definition.default;input.dispatchEvent(new Event("input",{bubbles:true}));}});node.append(reset);
      }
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
    const semantics=[definition.help,definition.unit?"Unit: "+definition.unit:"",definition.min!==undefined?(resolved.ui?.widget==="slider"?"Default min: ":"Min: ")+definition.min:"",definition.max!==undefined?(resolved.ui?.widget==="slider"?"Default max: ":"Max: ")+definition.max:"",definition.default!==undefined?"Default: "+(typeof definition.default==="object"?"predefined values":JSON.stringify(definition.default)):""].filter(Boolean).join(" · ");
    const tip=document.createElement("button");tip.type="button";tip.className="help-tip";tip.innerHTML=AppDGoIcons.svg("help");tip.title=semantics;tip.setAttribute("aria-label",(definition.label||path)+": "+semantics);node.insertBefore(tip,title.nextSibling);
    const help=document.createElement("small");help.className="field-help control-help";help.textContent=semantics;
    if(definition.apply==="restart")help.textContent+=" Requires app restart.";node.append(help);
    const readValue=read;
    const disable=disabled=>{node.querySelectorAll("input,select,textarea,button").forEach(input=>input.disabled=disabled||(input!==enable&&!enabled));for(const child of childControls)child.disable(disabled||!enabled);};
    disable(false);
    return {node,read:()=>enabled?readValue():undefined,disable};
  }
  let nextControlID=0;
  function buildFields(config={}) {
    const type=currentType();
    $("type-description").textContent=type?.description||"";$("config-description").textContent=type?.config_description||"";
    $("instance-fields").replaceChildren();$("instance-fixed-fields").replaceChildren();fields.clear();const groups=new Map();
    $("instance-json").value="{}";$("instance-use-json").checked=false;
    $("tunable-section").hidden=$("instance-fixed").hidden=!type;
    if(!type) {updateSaveLabel();return;}
    for(const definition of type.fields) {
      const section=fieldSection(definition,type);
      let parent=$(section==="tunable"?"instance-fields":"instance-fixed-fields");const group=definition.ui?.group, key=section+":"+group;
      if(group) {if(!groups.has(key)){const fieldset=document.createElement("fieldset"),legend=document.createElement("legend");legend.textContent=group;fieldset.append(legend);groups.set(key,fieldset);parent.append(fieldset);}parent=groups.get(key);}
      const control=makeControl(definition,config[definition.name]??definition.default,definition.name,type.types||{});fields.set(definition.name,control);parent.append(control.node);
    }
    $("empty-tunables").hidden=type.fields.some(field=>fieldSection(field,type)==="tunable");
    $("instance-fixed").hidden=!type.fields.some(field=>fieldSection(field,type)==="fixed");
    updateJSON();
  }
  function canLeaveEditor() {
    if(saving) {notice("Wait for the current save to finish.");return false;}
    return !instanceDirty||confirm("Discard your unsaved instance changes?");
  }
  function setFullSettings(show) {
    fullSettings=show;
    $("instance-editor").classList.toggle("is-compact",!!editing&&!show);
    $("instance-editor").classList.toggle("show-all-settings",show);
    $("instance-form").querySelectorAll(".slider-range-editor").forEach(control=>control.hidden=!show);
    $("instance-info").hidden=$("instance-json-panel").hidden=!show;
    $("instance-fixed").hidden=!show||!currentType()?.fields.some(field=>fieldSection(field,currentType())==="fixed");
    $("instance-info").open=$("instance-fixed").open=show;
    $("instance-settings").setAttribute("aria-expanded",String(show));
    AppDGoIcons.set($("instance-settings"),"settings",show?"Hide all settings":"Show all settings");
  }
  function openEditor(typeID,instance=null,{full=false,force=false,scroll=true,draft=null}={}) {
    if(!force&&!canLeaveEditor())return false;
    const initial=instance||draft;
    editing=instance;instanceDirty=!!draft;sliderRanges=structuredClone(initial?.slider_ranges||{});formFeedback("");$("reload-instance").hidden=true;
    $("instance-editor").classList.toggle("is-creating",!instance);
    showView("apps");
    $("instance-type").value=typeID;$("instance-type").disabled=!!instance;
    const autoID=!!draft&&!draft.id, idInput=$("instance-id");
    generatedID=!instance&&!autoID&&typeID?unusedID(typeID):"";
    idInput.value=initial?.id||generatedID;idInput.disabled=!!instance;idInput.required=!autoID;
    idInput.placeholder=autoID?"Assigned from display name":"bedroom-timer";
    $("instance-name").value=initial?.name||types.find(type=>type.id===typeID)?.name||"";
    initialTags=initial?.tags||[];
    $("instance-room").value=initial?.room_name||"";$("instance-tags").value=initialTags.join(", ");
    $("instance-enabled").checked=initial?.enabled??true;$("instance-use-json").checked=false;
    $("instance-editor-title").textContent=instance?instance.name:"Create instance";
    $("instance-editor-description").textContent=instance?"Edit tunable values below. Use settings for identity, entities and the full configuration.":"Choose an app type, fill in its settings, and review the configuration JSON.";
    $("instance-json-panel").open=false;
    buildFields(initial?.config||{});setFullSettings(!instance||full);
    if(draft){$("instance-json").value=JSON.stringify(draft.config,null,2);$("instance-use-json").checked=true;for(const control of fields.values())control.disable(true);$("instance-json-panel").open=true;updateSaveLabel();formFeedback(autoID?"Review the settings and enabled state before creating. Leave the ID blank to generate it from the display name.":"Imported JSON is selected for saving. Review it below, or clear Save this JSON to edit the generated fields.");}
    $("instance-settings").hidden=!instance;
    const exportLink=$("export-instance");
    exportLink.hidden=!instance;
    if(instance)exportLink.href="/api/app-instances/"+encodeURIComponent(instance.id)+"/export";
    $("delete-selected-instance").hidden=$("selected-instance-counters").hidden=!instance;
    $("instance-selection-help").hidden=true;
    $("instance-editor").hidden=false;
    if(snapshot)window.renderAppInstances(snapshot.apps);
    if(scroll)$("instance-editor").scrollIntoView({block:"nearest",behavior:"smooth"});return true;
  }
  function closeEditor(force=false) {
    if(!force&&!canLeaveEditor())return;
    $("instance-editor").hidden=true;$("instance-selection-help").hidden=false;editing=null;instanceDirty=false;
    if(snapshot)window.renderAppInstances(snapshot.apps);
  }
  window.renderAppInstances=apps=>{
    for(const picker of $("instance-form").querySelectorAll("[data-entity-picker]"))picker.refreshEntities();
    const filtered=apps.filter(app=>{
      const instance=instances.find(instance=>instance.id===app.id),type=types.find(type=>type.id===instance?.type);
      return matchesSearch($("instance-search").value,[app.id,app.title,instance?.name,instance?.room_name,instance?.type,type?.name,...(instance?.tags||[])]);
    });
    $("instance-count").textContent=`${filtered.length} of ${apps.length} instance${apps.length===1?"":"s"}`;
    const html=filtered.map(app=>{
      const managed=instances.find(instance=>instance.id===app.id),type=types.find(type=>type.id===managed?.type);
      const selected=editing?.id===app.id,locked=saving||(selected&&instanceDirty)||app.config_pending;
      return `<tr ${managed?`data-select-instance="${esc(app.id)}" tabindex="0" aria-selected="${selected}"`:""} class="${selected?"selected":""}"><td>${managed?`<button type="button" class="row-name" data-edit-instance="${esc(app.id)}">${esc(managed.name)}</button>`:esc(app.title||app.id)}<small>${esc(app.id)}${app.restart_required?" · Restart required":""}</small>${!managed&&app.url?`<a href="${esc(app.url)}">Runtime controls</a>`:""}</td><td>${esc(type?.name||managed?.type||"Compiled app")}</td><td>${esc(managed?.room_name||"—")}</td><td>${tagsHTML(managed?.tags)}</td><td>${managed?`<button type="button" class="icon-button" aria-label="Restart ${esc(managed.name)}" data-restart-instance="${esc(app.id)}" ${!app.enabled||locked?"disabled":""} title="${locked?"Save or discard edits before restarting":"Restart this app using its saved configuration"}">${AppDGoIcons.svg("restart")}</button>`:"—"}</td><td>${managed?`<label class="enabled-state ${managed.enabled?"is-enabled":"is-disabled"}"><span class="mac-switch"><input type="checkbox" role="switch" class="ios-switch" data-toggle-instance="${esc(app.id)}" aria-label="Enable ${esc(managed.name)}" ${managed.enabled?"checked":""} ${locked?"disabled":""}><span class="switch-track" aria-hidden="true"></span></span><span>${managed.enabled?"On":"Off"}</span></label>`:`<span>${app.enabled?"✓ Enabled":"✕ Disabled"}</span>`}</td></tr>`;
    }).join("")||`<tr><td colspan="6" class="empty-state">${apps.length?"No instances match your search.":"No instances yet. Use + to create one."}</td></tr>`;
    if(lastInstanceRows!==html){$("app-list").innerHTML=html;lastInstanceRows=html;}
    for(const control of $("app-list").querySelectorAll("[data-toggle-instance]"))control.checked=!!instances.find(instance=>instance.id===control.dataset.toggleInstance)?.enabled;
    const selected=apps.find(app=>app.id===editing?.id);
    $("selected-instance-status").textContent=selected?`${selected.error||(!selected.enabled?"Disabled":selected.ready?"Ready":selected.phase||"Waiting for Home Assistant")} · Saved ${selected.revision} / Applied ${selected.applied_revision}${selected.restart_required?" · Restart required":""}${instanceDirty?" · Unsaved changes":""}`:"";
    $("selected-runtime-controls").hidden=!selected?.url;
    if(selected?.url)$("selected-runtime-controls").href=selected.url;
    $("selected-instance-counters").disabled=!selected?.enabled;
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
      const catalogueChanged=JSON.stringify(newTypes)!==JSON.stringify(types)||!$("instance-type").options.length;types=newTypes;instances=newInstances;
      if(catalogueChanged) {
        renderCatalogue();
        const selection=$("instance-type").value;
        $("instance-type").replaceChildren();const placeholder=document.createElement("option");placeholder.value="";placeholder.textContent="Choose an app type…";placeholder.disabled=true;$("instance-type").append(placeholder);
        for(const type of types) { const option=document.createElement("option");option.value=type.id;option.textContent=type.name;$("instance-type").append(option); }
        $("instance-type").value=selection;
      }
      if(requestedInstance) {
        const instance=instances.find(instance=>instance.id===requestedInstance);
        requestedInstance=null;
        if(instance) openEditor(instance.type,instance);
      }
      if(editing&&!instanceDirty&&!saving&&!$("apps-view").hidden) {
        const latest=instances.find(instance=>instance.id===editing.id);
        if(latest&&latest.revision!==editing.revision)openEditor(latest.type,latest,{force:true,full:fullSettings,scroll:false});
      }
      $("create-instance").disabled=!types.length;
      if(!pagefireDirty&&!pagefireSaving) {pagefireRevision=pf.revision;$("pagefire-url").value=pf.url;$("pagefire-enabled").checked=pf.enabled;}
      $("pagefire-key").placeholder=pf.key_configured?"Saved key · enter only to replace":"Enter ingestion key";
      $("test-pagefire").disabled=pagefireDirty||pagefireSaving||!pf.enabled||!pf.key_configured;
      if(snapshot) window.renderAppInstances(snapshot.apps);
      if(selectedCounter&&!snapshot?.apps.some(app=>app.id===selectedCounter&&app.enabled)) {selectedCounter="";$("counter-panel").hidden=true;}
      await refreshCounters();
    } catch(error) { notice(error.message,true); } finally { loading=false; }
  }
  $("app-type-search").addEventListener("input",renderCatalogue);
  $("app-type-list").addEventListener("click",event=>{const row=event.target.closest("[data-select-type]");if(row){selectedType=row.dataset.selectType;renderCatalogue();}});
  $("app-type-list").addEventListener("keydown",event=>{if(event.target.matches("tr")&&["Enter"," "].includes(event.key)){event.preventDefault();selectedType=event.target.dataset.selectType;renderCatalogue();}});
  $("create-selected-type").addEventListener("click",()=>openEditor(selectedType));
  $("import-instance").addEventListener("click",()=>{$("bulk-import-panel").hidden=true;$("instance-import-panel").hidden=false;$("instance-import-error").hidden=true;$("instance-import-panel").scrollIntoView({block:"nearest"});$("instance-import-json").focus();});
  $("close-instance-import").addEventListener("click",()=>{$("instance-import-panel").hidden=true;});
  $("review-instance-import").addEventListener("click",async event=>{
    const button=event.currentTarget, input=$("instance-import-json"), text=input.value, panel=$("instance-import-panel");
    $("instance-import-error").hidden=true;
    button.disabled=true;
    try {
      let value;
      try {value=JSON.parse(text);} catch { /* YAML is parsed by the server. */ }
      const legacyJSON=value&&typeof value==="object"&&Object.hasOwn(value,"id");
      const draft=legacyJSON?InstanceJSON.validate(value,types):InstanceJSON.validate(await api("/api/app-instances/import-preview","POST",text,"application/yaml"),types,false);
      if(panel.hidden||input.value!==text)return;
      if(instances.some(instance=>instance.id===draft.id))throw new Error(`Instance ID "${draft.id}" already exists. Choose another id in the JSON.`);
      if(openEditor(draft.type,null,{draft}))panel.hidden=true;
    } catch(error) {
      if(!panel.hidden&&input.value===text){$("instance-import-error").textContent=error.message;$("instance-import-error").hidden=false;}
    } finally {button.disabled=false;}
  });
  const bulkPanel=$("bulk-import-panel"), bulkFile=$("bulk-import-file");
  const bulkReview=$("preview-bulk-import"), bulkApply=$("apply-bulk-import");
  const bulkPreview=$("bulk-import-preview"), bulkFeedback=$("bulk-import-feedback");
  const bulkPath="/api/app-instances/import-bulk";
  let reviewedFile;
  function showBulkFeedback(message,error=false) {
    bulkFeedback.textContent=message;
    bulkFeedback.classList.toggle("error",error);
    bulkFeedback.hidden=!message;
  }
  function setBulkBusy(busy) {
    bulkFile.disabled=busy;
    bulkReview.disabled=busy||!bulkFile.files[0];
    bulkApply.disabled=busy||!reviewedFile;
  }
  $("bulk-import-instances").addEventListener("click",()=>{
    $("instance-import-panel").hidden=true;
    bulkPanel.hidden=false;
    bulkPanel.scrollIntoView({block:"nearest"});
    bulkFile.focus();
  });
  $("close-bulk-import").addEventListener("click",()=>{bulkPanel.hidden=true;});
  bulkFile.addEventListener("change",()=>{
    reviewedFile=undefined;
    bulkPreview.hidden=true;
    showBulkFeedback("");
    setBulkBusy(false);
  });
  bulkReview.addEventListener("click",async()=>{
    const file=bulkFile.files[0];
    if(!file||bulkFile.disabled)return;
    reviewedFile=undefined;
    bulkPreview.hidden=true;
    setBulkBusy(true);
    showBulkFeedback("Validating the manifest…");
    try {
      const {entries}=await api(bulkPath+"/preview","POST",file,"application/yaml");
      const count=entries.filter(entry=>entry.action==="create").length;
      $("bulk-import-entries").innerHTML=entries.map(entry=>
        `<tr><td>${esc(entry.name)}<br><small>${esc(entry.id)}</small></td><td>${esc(entry.type)}</td><td>${entry.enabled?"Yes":"No"}</td><td>${entry.action==="create"?"Append":"Skip existing ID"}</td></tr>`
      ).join("");
      bulkPreview.hidden=false;
      if(count)reviewedFile=file;
      showBulkFeedback(`${count} to append, ${entries.length-count} to skip.`);
    } catch(error) {showBulkFeedback(error.message,true);}
    finally {setBulkBusy(false);}
  });
  $("bulk-import-form").addEventListener("submit",async event=>{
    event.preventDefault();
    if(!reviewedFile||bulkFile.disabled)return;
    const file=reviewedFile;
    reviewedFile=undefined;
    setBulkBusy(true);
    bulkPreview.hidden=true;
    showBulkFeedback("Saving instances…");
    try {
      const {operation_id}=await api(bulkPath,"POST",file,"application/yaml");
      const operation=await waitOperation(operation_id);
      if(operation.status==="pending")throw new Error("Import is still pending. Check recent activity before importing again.");
      const {created_ids,skipped_ids,apply_failed_ids=[]}=operation.result;
      const summary=`Appended ${created_ids.length}, skipped ${skipped_ids.length}.`;
      const failed=apply_failed_ids.length>0;
      showBulkFeedback(failed?`${summary} Saved but could not load: ${apply_failed_ids.join(", ")}.`:summary,failed);
      await refresh();
      await refreshPlatform();
    } catch(error) {showBulkFeedback(error.message,true);}
    finally {setBulkBusy(false);}
  });
  $("reload-instance").addEventListener("click",async()=>{if(!editing||!canLeaveEditor())return;const id=editing.id;try{instances=await api("/api/app-instances");const latest=instances.find(instance=>instance.id===id);if(!latest)throw new Error("This instance no longer exists.");openEditor(latest.type,latest,{force:true,full:fullSettings});}catch(error){formFeedback(error.message,true);}});
  $("create-instance").addEventListener("click",()=>openEditor(""));
  $("instance-search").addEventListener("input",()=>{if(snapshot)window.renderAppInstances(snapshot.apps);});
  $("instance-type").addEventListener("change",()=>{sliderRanges={};const id=$("instance-id");if(id.required&&(!id.value||id.value===generatedID)){generatedID=unusedID($("instance-type").value);id.value=generatedID;}if(!$("instance-name").value.trim())$("instance-name").value=currentType()?.name||"";buildFields();setFullSettings(true);});
  $("instance-settings").addEventListener("click",()=>setFullSettings(!fullSettings));
  $("close-instance-editor").addEventListener("click",()=>closeEditor());
  $("instance-form").addEventListener("input",()=>{instanceDirty=true;if(snapshot)window.renderAppInstances(snapshot.apps);});
  $("instance-form").addEventListener("click",event=>{if(event.target.closest(".config-control button")&&!event.target.closest(".help-tip,.entity-manage")){instanceDirty=true;if(snapshot)window.renderAppInstances(snapshot.apps);}});
  $("instance-form").addEventListener("change",()=>{instanceDirty=true;if(snapshot)window.renderAppInstances(snapshot.apps);});
  $("instance-form").addEventListener("invalid",event=>{setFullSettings(true);formFeedback(event.target.validationMessage||"Complete the highlighted field.",true);for(let parent=event.target.parentElement;parent&&parent!==event.currentTarget;parent=parent.parentElement)if(parent.tagName==="DETAILS")parent.open=true;},true);
  $("instance-json").addEventListener("input",()=>{$("instance-use-json").checked=true;for(const control of fields.values()) control.disable(true);updateSaveLabel();});
  $("instance-use-json").addEventListener("change",()=>{for(const control of fields.values()) control.disable($("instance-use-json").checked);updateSaveLabel();});
  $("instance-form").addEventListener("submit",async event=>{
    event.preventDefault();if(saving)return;formFeedback("");$("reload-instance").hidden=true;saving=true;for(const element of $("instance-form").elements)element.disabled=true;
    const showAll=fullSettings;
    try {
      const config=$("instance-use-json").checked?JSON.parse($("instance-json").value):fieldConfig();
      const tagText=$("instance-tags").value, tags=tagText===initialTags.join(", ")?initialTags:tagText.split(",").map(tag=>tag.trim()).filter(Boolean);
      const input={id:$("instance-id").value.trim(),name:$("instance-name").value.trim(),room_name:$("instance-room").value.trim(),tags,type:$("instance-type").value,enabled:$("instance-enabled").checked,expected_revision:editing?.revision||0,schema_version:currentType().schema_version,slider_ranges:sliderRanges,config};
      const path="/api/app-instances"+(editing?"/"+encodeURIComponent(editing.id):"");
      const operation=await command(path,editing?"PUT":"POST",input);
      if(operation.status==="pending")throw new Error("Save is still pending. Check recent activity before editing again.");
      instances=await api("/api/app-instances");instanceDirty=false;await refresh();
      const id=operation.result?.instance_id||input.id;
      openEditor(input.type,instances.find(instance=>instance.id===id),{force:true,full:editing?showAll:false,scroll:false});
      const message=!input.enabled?"Configuration saved.":operation.result?.restart_required?"Configuration saved. Restart this app to apply it.":"Configuration saved and applied.";notice(message);formFeedback(message);
    } catch(error) {formFeedback(error.message,true);$("reload-instance").hidden=!(editing&&error.status===409);} finally {saving=false;for(const element of $("instance-form").elements)element.disabled=false;$("instance-id").disabled=$("instance-type").disabled=!!editing;for(const control of fields.values())control.disable($("instance-use-json").checked);updateSaveLabel();if(snapshot)window.renderAppInstances(snapshot.apps);}
  });
  async function instanceAction(action,id,control) {
    const instance=instances.find(instance=>instance.id===id);if(!instance||saving)return;
    if(control)control.disabled=true;
    try {
      if(action==="counter") {selectedCounter=id;$("counter-title").textContent="Debug counters · "+id;$("counter-rows").replaceChildren();$("counter-panel").hidden=false;await refreshCounters();return;}
      if(action==="delete") {
        if(!confirm("Delete this instance and cancel its running timers?"))return;
        const op=await command("/api/app-instances/"+encodeURIComponent(id)+"?expected_revision="+instance.revision,"DELETE");
        if(op.status==="pending")throw new Error("Delete is still pending. Check recent activity.");
        if(editing?.id===id)closeEditor(true);
      } else if(action==="restart") {
        const op=await command("/api/app-instances/"+encodeURIComponent(id)+"/restart","POST",{expected_revision:instance.revision});if(op.status==="pending")throw new Error("Restart is still pending.");
      } else {
        const op=await command("/api/app-instances/"+encodeURIComponent(id),"PUT",{...instance,enabled:!instance.enabled,expected_revision:instance.revision,revision:undefined});if(op.status==="pending")throw new Error("Save is still pending.");
      }
      instances=await api("/api/app-instances");await refresh();
      if(editing?.id===id&&!instanceDirty)openEditor(instance.type,instances.find(instance=>instance.id===id),{force:true,full:fullSettings,scroll:false});
      notice(action==="restart"?"App restarted. Input readiness is shown in its status.":action==="delete"?"Instance removed.":"App configuration saved.");
    } catch(error){notice(error.message,true);}finally{if(control)control.disabled=false;if(snapshot)window.renderAppInstances(snapshot.apps);}
  }
  $("app-list").addEventListener("click",event=>{
    const action=event.target.closest("[data-toggle-instance],[data-restart-instance]")||event.target.closest(".enabled-state")?.querySelector("[data-toggle-instance]");
    if(action){if(action.disabled)return;if(event.target!==action)event.preventDefault();instanceAction(action.dataset.restartInstance?"restart":"toggle",action.dataset.restartInstance||action.dataset.toggleInstance,action);return;}
    const row=event.target.closest("[data-select-instance]");
    if(row&&editing?.id!==row.dataset.selectInstance){const instance=instances.find(instance=>instance.id===row.dataset.selectInstance);if(instance)openEditor(instance.type,instance);}
  });
  $("app-list").addEventListener("keydown",event=>{if(event.target.matches("tr")&&["Enter"," "].includes(event.key)){event.preventDefault();const instance=instances.find(instance=>instance.id===event.target.dataset.selectInstance);if(instance&&editing?.id!==instance.id)openEditor(instance.type,instance);}});
  $("delete-selected-instance").addEventListener("click",event=>instanceAction("delete",editing?.id,event.currentTarget));
  $("selected-instance-counters").addEventListener("click",event=>instanceAction("counter",editing?.id,event.currentTarget));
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
