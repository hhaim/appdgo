const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const {test}=require('node:test');
const {JSDOM,VirtualConsole}=require('jsdom');
const assets=path.join(__dirname,'static');
const copy=value=>structuredClone(value);
const field=(name,type,extra={})=>({name,type,label:name,help:`Help for ${name}.`,required:true,apply:'live',...extra});
const schedule={rules:[{start:{d:1,t:'18:00'},end:{d:1,t:'20:00'},mode:'evening'}]};
const type={id:'playground',name:'Playground',description:'Inert control examples.',tags:['testing'],schema_version:1,config_description:'Example values only.',types:{'Schedule@1':{fields:[]}},fields:[
  field('brightness','integer',{label:'Brightness',unit:'%',min:0,max:100,default:60,ui:{widget:'slider',group:'Controls'}}),
  field('active','boolean',{default:true,ui:{widget:'toggle',group:'Controls'}}),
  field('message','string',{default:'Hello',ui:{group:'Controls'}}),
  field('mode','select',{default:'eco',options:['eco','boost'],ui:{widget:'dropdown',group:'Controls'}}),
  field('delay','number',{default:1.25,min:0,max:60,ui:{widget:'number_input',step:0.25,group:'Controls'}}),
  field('weekly','Schedule@1',{default:schedule,ui:{widget:'weekly_schedule',section:'tunable'}}),
  field('entity','entity',{default:'light.playground',apply:'restart',ui:{section:'fixed'}})
]};
const config={brightness:60,active:true,message:'Hello',mode:'eco',delay:1.25,weekly:schedule,entity:'light.playground'};
async function settle(){for(let i=0;i<10;i++)await new Promise(setImmediate);}

async function setup(t,{trackedEntities=[],appEntities,entityDomains,backupRequest,bulkRequest,activeTimers=0,operations=[],view='apps',runtimeStatus={}}={}){
  const appType=copy(type);if(entityDomains)appType.fields.find(field=>field.name==='entity').ui.domains=entityDomains;
  const errors=[],polls=[],writes=[],instances=[{id:'saved',name:'Saved demo',type:'playground',enabled:true,room_name:'bedroom',tags:['global','timer'],revision:1,schema_version:1,config:copy(config),slider_ranges:{brightness:{min:10,max:90}}}];
  const console=new VirtualConsole();console.on('jsdomError',error=>errors.push(error));
  const dom=new JSDOM(fs.readFileSync(path.join(assets,'index.html'),'utf8'),{url:`http://localhost:8080/${view?`?view=${view}`:''}`,runScripts:'outside-only',virtualConsole:console});
  const w=dom.window,d=w.document;
  let frigate={revision:0,url:'',telegram_chat_id:'',telegram_bot_token_configured:false};
  w.structuredClone=copy;w.HTMLElement.prototype.scrollIntoView=()=>{};w.confirm=()=>true;
  w.setInterval=fn=>{polls.push(fn);return polls.length;};
  const snapshot=()=>({settings:{revision:1,hass_url:'http://localhost:18123',timezone:'UTC'},status:{phase:'ready',ready:true,active_timers:activeTimers,local_time:'2026-11-20T10:00:00Z',...runtimeStatus},entities:trackedEntities,app_entities:appEntities,timers:[],operations,apps:instances.map(instance=>({id:instance.id,title:instance.name,enabled:instance.enabled,ready:instance.enabled,revision:instance.revision,applied_revision:instance.enabled?instance.revision:0}))});
  w.fetch=async(url,options={})=>{
    if(backupRequest&&url.startsWith('/api/state/'))return backupRequest(url,options);
    if(bulkRequest&&(url.startsWith('/api/app-instances/import-bulk')||url==='/api/operations/bulk'))return bulkRequest(url,options);
    if(url==='/api/app-instances/import-preview'){
      assert.equal(options.headers['Content-Type'],'application/yaml');
      if(options.body==='name: Room copy\ntype: playground'){
        const draft={name:'Room copy',type:'playground',enabled:false,schema_version:1,tags:['one, two'],slider_ranges:{brightness:{min:10,max:90}},config};
        return {ok:true,json:async()=>copy(draft)};
      }
      return {ok:false,status:422,json:async()=>({error:'Invalid YAML'})};
    }
    const method=options.method||'GET',body=options.body?JSON.parse(options.body):undefined;
    let result;
    if(method==='GET'){
      if(url==='/api/profile')result={profile:'real'};
      else if(url==='/api/snapshot')result=snapshot();
      else if(url==='/api/app-types')result=[appType];
      else if(url==='/api/app-instances')result=instances;
      else if(url==='/api/dashboards')result={revision:'',entries:[]};
      else if(url==='/api/settings/pagefire')result={revision:0,url:'',enabled:false,key_configured:false};
      else if(url==='/api/settings/frigate')result=frigate;
      else throw new Error(`Unexpected GET ${url}`);
    }else{
      writes.push({url,method,body:copy(body)});
      if(url.endsWith('/restart'))result={status:'completed'};
      else if(method==='POST'&&url==='/api/settings/frigate/test')result={status:'completed'};
      else if(method==='PUT'&&url==='/api/settings/frigate'){
        assert.equal(body.expected_revision,frigate.revision);
        frigate={revision:frigate.revision+1,url:body.url,telegram_chat_id:body.telegram_chat_id,
          telegram_bot_token_configured:body.telegram_bot_token===undefined?frigate.telegram_bot_token_configured:!!body.telegram_bot_token};
        result={status:'completed'};
      }
      else if(method==='POST'&&url==='/api/entities'){trackedEntities.push({entity_id:body.entity_id,name:body.name,state:{usable:false,value:''}});result={status:'completed'};}
      else if(method==='POST'&&url==='/api/app-instances'){
        if(instances.some(instance=>instance.id===body.id))return {ok:false,status:409,json:async()=>({error:`Instance ID "${body.id}" already exists. Choose a different ID or edit the existing instance.`})};
        const id=body.id||body.name.toLowerCase().replaceAll(' ','-');
        instances.push({...copy(body),id,revision:1});result={status:'completed',result:{instance_id:id}};
      }else if(method==='PUT'&&url.startsWith('/api/app-instances/')){
        const current=instances.find(instance=>instance.id===body.id);
        if(current.revision!==body.expected_revision)return {ok:false,status:409,json:async()=>({error:'This instance changed since you opened it. Reload the saved instance before saving your changes.'})};
        Object.assign(current,copy(body),{revision:current.revision+1});result={status:'completed'};
      }else throw new Error(`Unexpected write ${method} ${url}`);
    }
    return {ok:true,status:200,json:async()=>copy(result)};
  };
  const style=d.createElement('style');style.textContent=fs.readFileSync(path.join(assets,'appdgo.css'),'utf8');d.head.append(style);
  const context=dom.getInternalVMContext();
  for(const script of d.querySelectorAll('script[src]'))vm.runInContext(fs.readFileSync(path.join(assets,path.basename(script.src)),'utf8'),context,{filename:path.basename(script.src)});
  await settle();
  t.after(()=>{dom.window.close();assert.deepEqual(errors,[],'DOM execution errors');});
  const get=id=>d.getElementById(id);
  const input=(id,value)=>{const el=get(id);el.value=value;el.dispatchEvent(new w.Event('input',{bubbles:true}));return el;};
  const select=(id,value)=>{const el=get(id);el.value=value;el.dispatchEvent(new w.Event('input',{bubbles:true}));el.dispatchEvent(new w.Event('change',{bubbles:true}));};
  const create=()=>{get('create-instance').click();select('instance-type','playground');input('instance-id','new-demo');input('instance-name','New demo');};
  return {w,d,get,input,select,create,writes,instances,polls};
}

test('dashboard shows the runtime timer count without manual turn-offs',async t=>{
  const {get}=await setup(t,{activeTimers:1,view:'entities'});
  assert.equal(get('timer-count').textContent,'1');
  assert.match(get('timer-list').textContent,/No scheduled turn-offs/);
});

test('Frigate Settings can test a draft and save a write-only Telegram token',async t=>{
  const {d,get,input,writes}=await setup(t,{view:'settings'});
  assert.equal(get('test-frigate').disabled,true);
  input('frigate-url','http://frigate:5000');
  input('frigate-telegram-chat','-123456');
  input('frigate-telegram-token','12345:mock-token');
  get('test-frigate').click();
  await settle();
  assert.deepEqual(writes[0],{url:'/api/settings/frigate/test',method:'POST',body:{url:'http://frigate:5000'}});
  d.querySelector('#frigate-form button[type=submit]').click();
  await settle();
  assert.deepEqual(writes[1].body,{url:'http://frigate:5000',expected_revision:0,telegram_chat_id:'-123456',telegram_bot_token:'12345:mock-token'});
  assert.equal(get('frigate-telegram-token').value,'');
  assert.match(get('frigate-telegram-token').placeholder,/Saved token/);
});

test('Dashboards is first in both menus and opens at the root URL',async t=>{
  const {d,get}=await setup(t,{view:null});
  assert.equal(get('page-title').textContent,'Dashboards');
  assert.equal(get('dashboards-view').hidden,false);
  assert.equal(get('entities-view').hidden,true);
  for(const menu of ['.sidebar-nav','.mobile-tabs']){
    const first=d.querySelector(`${menu} [data-view]`);
    assert.equal(first.dataset.view,'dashboards');
    assert.equal(first.getAttribute('aria-current'),'page');
  }
});

test('dashboard refreshes inbound HA updates and outbound service calls',async t=>{
  const runtimeStatus={ha_off_to_on_events_total:0,ha_service_calls_total:0};
  const {get,polls}=await setup(t,{runtimeStatus});
  assert.equal(get('ha-off-to-on-count').textContent,'0');
  assert.equal(get('ha-service-call-count').textContent,'0');

  runtimeStatus.ha_off_to_on_events_total=3;
  runtimeStatus.ha_service_calls_total=6;
  await polls[0]();
  assert.equal(get('ha-off-to-on-count').textContent,'3');
  assert.equal(get('ha-service-call-count').textContent,'6');
});

test('Recent activity is a separate view with the 20 newest operations',async t=>{
  const operations=Array.from({length:30},(_,i)=>({kind:`operation_${30-i}`,status:'completed'}));
  const {d,get}=await setup(t,{operations,view:'activity'});
  const activity=get('activity-view');
  const desktopTab=d.querySelector('.sidebar-nav [data-view="activity"]');
  const mobileTab=d.querySelector('.mobile-tabs [data-view="activity"]');
  assert.equal(activity.hidden,false);
  assert.equal(get('page-title').textContent,'Recent activity');
  assert.equal(desktopTab.getAttribute('aria-current'),'page');
  const rows=[...activity.querySelectorAll('.list-row strong')].map(row=>row.textContent);
  assert.deepEqual(rows,operations.slice(0,20).map(op=>op.kind.replaceAll('_',' ')));

  d.querySelector('.sidebar-nav [data-view="entities"]').click();
  assert.equal(activity.hidden,true);
  mobileTab.click();
  assert.equal(activity.hidden,false);
  assert.equal(get('entities-view').hidden,true);
  assert.equal(mobileTab.getAttribute('aria-current'),'page');
});

test('bulk YAML upload previews the exact file before appending and shows saved results',async t=>{
  const calls=[];
  const entries=[
    {id:'new-room',name:'New room',type:'playground',enabled:false,action:'create'},
    {id:'saved',name:'Saved demo',type:'playground',enabled:true,action:'skip'},
  ];
  const ui=await setup(t,{bulkRequest:async(url,options)=>{
    calls.push(url);
    if(url==='/api/operations/bulk'){
      ui.instances.push({id:'new-room',name:'New room',type:'playground',enabled:false,revision:1,config:copy(config)});
      return {ok:true,json:async()=>({status:'completed',finished_at:'now',result:{created_ids:['new-room'],skipped_ids:['saved']}})};
    }
    assert.equal(options.method,'POST');
    assert.equal(options.headers['Content-Type'],'application/yaml');
    assert.equal(options.body,file);
    return {ok:true,json:async()=>url.endsWith('/preview')?{entries}:{operation_id:'bulk'}};
  }});
  ui.get('bulk-import-instances').click();
  const input=ui.get('bulk-import-file');
  const file=new ui.w.File(['instances: []'],'instances.yaml');
  Object.defineProperty(input,'files',{value:[file]});
  input.dispatchEvent(new ui.w.Event('change'));
  assert.equal(ui.get('apply-bulk-import').disabled,true);
  ui.get('preview-bulk-import').click();await settle();
  assert.deepEqual(calls,['/api/app-instances/import-bulk/preview']);
  assert.match(ui.get('bulk-import-entries').textContent,/Skip existing ID/);
  assert.equal(ui.get('apply-bulk-import').disabled,false);
  ui.get('bulk-import-form').dispatchEvent(new ui.w.Event('submit',{cancelable:true}));await settle();
  assert.deepEqual(calls,['/api/app-instances/import-bulk/preview','/api/app-instances/import-bulk','/api/operations/bulk']);
  assert.match(ui.get('bulk-import-feedback').textContent,/Appended 1, skipped 1/);
  assert.equal(ui.get('apply-bulk-import').disabled,true);
  assert.ok(ui.d.querySelector('#app-list [data-select-instance="new-room"]'));
});

test('all saved instances have a direct YAML download from the list',async t=>{
  const ui=await setup(t);
  ui.input('instance-search','no matches');
  const link=ui.get('download-all-yaml');
  assert.equal(link.textContent,'Download all YAML');
  assert.equal(link.getAttribute('href'),'/api/app-instances/export-bulk');
  assert.equal(link.hasAttribute('download'),true);
  assert.equal(link.closest('#instances-panel').hidden,false);
});

test('Settings downloads a backup and shows the recovery path after uploading a file',async t=>{
  const calls=[];
  const ui=await setup(t,{backupRequest:async(url,options)=>{
    calls.push(url);
    assert.equal(options.method,'POST');
    assert.equal(options.headers['X-AppdGo'],'1');
    if(url==='/api/state/export')return {
      ok:true,headers:{get:()=>'attachment; filename="appdgo-real-test.backup.json"'},
      blob:async()=>new ui.w.Blob(['backup']),
    };
    assert.equal(options.headers['Content-Type'],'application/octet-stream');
    assert.equal(options.body.name,'appdgo-real-test.backup.json');
    return {ok:true,json:async()=>({database_path:'/data/recovered.sqlite'})};
  }});
  ui.d.querySelector('.sidebar-nav [data-view="settings"]').click();
  assert.equal(ui.get('settings-view').hidden,false);
  assert.equal(ui.get('restore-backup').disabled,true);
  let downloaded;
  ui.w.URL.createObjectURL=()=> 'blob:mock';
  ui.w.URL.revokeObjectURL=()=>{};
  ui.w.HTMLAnchorElement.prototype.click=function(){downloaded=this.download;};
  ui.get('download-backup').click();await settle();
  assert.equal(downloaded,'appdgo-real-test.backup.json');
  const field=ui.get('backup-file');
  Object.defineProperty(field,'files',{value:[new ui.w.File(['backup'],downloaded)]});
  field.dispatchEvent(new ui.w.Event('change'));
  ui.get('backup-form').dispatchEvent(new ui.w.Event('submit',{cancelable:true}));await settle();
  assert.deepEqual(calls,['/api/state/export','/api/state/import']);
  assert.equal(ui.get('backup-recovery').hidden,false);
  assert.equal(ui.get('backup-database-path').textContent,'/data/recovered.sqlite');
});

test('icon actions retain labels and a restart click on its SVG reaches the correct instance',async t=>{
  const ui=await setup(t);
  assert.equal(ui.get('create-instance').textContent.trim(),'');
  assert.equal(ui.get('create-instance').getAttribute('aria-label'),'New instance');
  assert.equal(ui.get('create-instance').title,'New instance');
  const restart=ui.d.querySelector('[data-restart-instance="saved"]');
  assert.equal(restart.textContent.trim(),'');assert.equal(restart.getAttribute('aria-label'),'Restart Saved demo');
  restart.querySelector('svg').dispatchEvent(new ui.w.MouseEvent('click',{bubbles:true}));await settle();
  assert.equal(ui.writes.length,1);assert.equal(ui.writes[0].url,'/api/app-instances/saved/restart');
});

test('slider ranges and values can exceed app defaults during creation and settings',async t=>{
  const ui=await setup(t);ui.create();
  ui.input('config-field-brightness-max','200');
  ui.input('config-field-brightness','150');
  assert.equal(ui.get('config-field-brightness-max').validationMessage,'');
  assert.equal(ui.get('config-field-brightness-max').hasAttribute('max'),false);
  assert.equal(ui.get('config-field-brightness-min').hasAttribute('min'),false);
  assert.equal(ui.get('config-field-brightness').hasAttribute('max'),false);
  assert.equal(ui.get('instance-form').checkValidity(),true);
  assert.equal(ui.get('config-field-brightness-slider').max,'200');
  assert.doesNotMatch(ui.get('instance-form').textContent,/Allowed by app/);
  ui.get('save-instance').click();await settle();
  assert.equal(ui.writes.length,1);assert.equal(ui.writes[0].method,'POST');
  assert.deepEqual(ui.writes[0].body.slider_ranges.brightness,{min:0,max:200});
  assert.equal(ui.writes[0].body.config.brightness,150);
  assert.equal(ui.get('instance-editor').classList.contains('is-compact'),true);
  ui.get('instance-settings').click();
  ui.input('config-field-brightness-min','-100');ui.input('config-field-brightness-max','300');
  ui.input('config-field-brightness','250');
  ui.get('save-instance').click();await settle();
  assert.equal(ui.writes.length,2);assert.equal(ui.writes[1].method,'PUT');
  assert.deepEqual(ui.writes[1].body.slider_ranges.brightness,{min:-100,max:300});
  assert.equal(ui.writes[1].body.config.brightness,250);
});

test('range edits only require numeric min below max and preserve the current value',async t=>{
  const ui=await setup(t);ui.create();
  ui.input('config-field-brightness-min','250');
  assert.equal(ui.get('config-field-brightness-max').getAttribute('aria-invalid'),'true');
  ui.get('save-instance').click();await settle();assert.equal(ui.writes.length,0);
  ui.input('config-field-brightness-max','300');
  assert.equal(ui.get('instance-form').checkValidity(),true);
  ui.get('save-instance').click();await settle();
  assert.deepEqual(ui.writes[0].body.slider_ranges.brightness,{min:250,max:300});
  assert.equal(ui.writes[0].body.config.brightness,60);
  // Plain numeric inputs retain their own explicitly declared app contract.
  assert.equal(ui.get('config-field-delay').min,'0');
  assert.equal(ui.get('config-field-delay').max,'60');
});

test('creation is vertical while selected instances hide setup until Settings is opened',async t=>{
  const ui=await setup(t);ui.create();
  const group=ui.d.querySelector('#instance-fields > fieldset');
  assert.match(ui.w.getComputedStyle(group).gridTemplateColumns.replaceAll(' ',''),/^minmax\(0,1fr\)$/);
  assert.equal(ui.get('instance-fixed').hidden,false);
  ui.get('close-instance-editor').click();ui.d.querySelector('[data-select-instance="saved"]').click();
  assert.equal(ui.get('instance-info').hidden,true);assert.equal(ui.get('instance-fixed').hidden,true);
  assert.equal(ui.get('instance-json-panel').hidden,true);
  assert.equal(ui.get('config-field-brightness-slider').min,'10');
  assert.equal(ui.get('config-field-brightness-slider').max,'90');
  ui.get('instance-settings').click();assert.equal(ui.get('instance-fixed').hidden,false);
});

test('tunable changes update JSON and survive status polling without rebuilding the draft',async t=>{
  const ui=await setup(t);ui.d.querySelector('[data-select-instance="saved"]').click();
  const message=ui.input('config-field-message','My unsaved text');
  ui.get('config-field-active').click();ui.select('config-field-mode','boost');ui.input('config-field-delay','2.5');
  let value=JSON.parse(ui.get('instance-json').value);
  assert.equal(value.active,false);assert.equal(value.mode,'boost');assert.equal(value.delay,2.5);
  await Promise.all(ui.polls.map(poll=>poll()));await settle();
  assert.equal(ui.get('config-field-message'),message);assert.equal(message.value,'My unsaved text');
  assert.equal(ui.d.querySelector('[data-restart-instance="saved"]').disabled,true);
  assert.equal(ui.get('config-field-active').getAttribute('role'),'switch');
  assert.ok(ui.get('config-field-active').nextElementSibling.classList.contains('switch-track'));
});

test('type descriptions remain read-only and instance search matches room plus tags',async t=>{
  const ui=await setup(t);
  ui.input('instance-search','bedroom timer');assert.equal(ui.d.querySelectorAll('#app-list tr[data-select-instance]').length,1);
  ui.input('instance-search','missing');assert.match(ui.get('app-list').textContent,/No instances match/);
  ui.d.querySelector('.sidebar [data-view="app-types"]').click();ui.input('app-type-search','testing');
  ui.d.querySelector('#app-type-list [data-select-type="playground"]').click();
  assert.equal(ui.get('app-type-detail').hidden,false);
  assert.equal(ui.get('app-type-detail').querySelectorAll('input,textarea,select').length,0);
});

test('schedule day-group addition updates ordinary weekly JSON with the chosen string value',async t=>{
  const ui=await setup(t);ui.d.querySelector('[data-select-instance="saved"]').click();
  const group=ui.d.querySelector('.schedule-preset select');group.value='except_shabbat';
  const mode=ui.d.querySelector('[aria-label="Common window Value / mode"]');mode.value='morning';
  ui.d.querySelector('.schedule-preset button').click();
  const rules=JSON.parse(ui.get('instance-json').value).weekly.rules;
  assert.equal(rules.length,7);assert.equal(rules[0].mode,'evening');
  assert.deepEqual(rules.slice(1).map(rule=>rule.start.d),[1,2,3,4,5,6]);
  assert.ok(rules.slice(1).every(rule=>rule.mode==='morning'));
  ui.d.querySelector('.schedule-preset button').click();
  assert.equal(JSON.parse(ui.get('instance-json').value).weekly.rules.length,7,'identical windows should not duplicate');
});


test('your entities show each tracking source once and preserve manual controls',async t=>{
  const state={usable:true,value:'on'};
  const trackedEntities=[
    {entity_id:'switch.manual',name:'Manual switch',state},
    {entity_id:'switch.shared',name:'Shared switch',state},
  ];
  const appEntities=[
    {entity_id:'switch.auto',state:{usable:false,value:'unavailable'},apps:[{id:'one',name:'App <one>'}]},
    {entity_id:'switch.shared',state,apps:[{id:'one',name:'App <one>'},{id:'two',name:'App two'}]},
  ];
  const ui=await setup(t,{trackedEntities,appEntities});
  ui.d.querySelector('.sidebar [data-view="entities"]').click();
  const [auto,manual,shared]=ui.get('entity-rows').rows;
  assert.equal(ui.get('entity-count').textContent,'3');
  assert.equal(ui.get('entity-rows').rows.length,3);
  assert.equal(auto.cells[1].querySelector('.state-badge').textContent,'Auto');
  assert.equal(auto.cells[1].querySelector('.entity-app').textContent,'App <one>');
  assert.equal(auto.cells[2].textContent,'unavailable');
  assert.equal(auto.querySelector('button'),null);
  assert.equal(manual.cells[1].textContent,'Manual');
  assert.equal(shared.cells[1].querySelector('.state-badge').textContent,'Auto + Manual');
  assert.deepEqual([...shared.querySelectorAll('.entity-app')].map(el=>el.textContent),['App <one>','App two']);
  assert.equal(shared.querySelector('[data-action="turn_off"]').disabled,false);
});

test('tracking an entity refreshes the visible picker without losing an unfinished instance',async t=>{
  const ui=await setup(t);ui.create();
  const message=ui.input('config-field-message','Keep this unfinished draft');
  const manual=ui.get('config-field-entity'),picker=ui.get('config-field-entity-picker');
  assert.equal(manual.value,'light.playground');assert.equal(picker.options.length,1);
  assert.match(picker.nextElementSibling.textContent,/Entities page first/);
  picker.parentElement.querySelector('.entity-manage').click();
  assert.equal(ui.get('entities-view').hidden,false);
  ui.input('entity-id','light.kitchen');ui.input('entity-name','Kitchen light');
  ui.get('entity-form').querySelector('button[type="submit"]').click();await settle();
  assert.equal(ui.writes[0].url,'/api/entities');
  assert.ok([...picker.options].some(option=>option.value==='light.kitchen'));
  ui.d.querySelector('.sidebar [data-view="apps"]').click();
  assert.equal(ui.get('config-field-message'),message);assert.equal(message.value,'Keep this unfinished draft');
  assert.equal(manual.value,'light.playground','refresh must not silently choose a different entity');
  ui.select('config-field-entity-picker','light.kitchen');
  assert.equal(manual.value,'light.kitchen');assert.equal(JSON.parse(ui.get('instance-json').value).entity,'light.kitchen');
  ui.get('save-instance').click();await settle();
  assert.equal(ui.writes.length,2);assert.equal(ui.writes[1].body.config.entity,'light.kitchen');
});

test('entity picker lists known matches despite a prefilled placeholder and supports manual IDs',async t=>{
  const trackedEntities=[
    {entity_id:'light.kitchen',name:'Kitchen light',state:{usable:false,value:''}},
    {entity_id:'switch.boiler',name:'Boiler',state:{usable:false,value:''}}
  ];
  const ui=await setup(t,{trackedEntities,entityDomains:['light']});ui.create();
  const picker=ui.get('config-field-entity-picker');
  assert.deepEqual([...picker.options].map(option=>option.value),['','light.kitchen']);
  assert.match(picker.options[1].textContent,/Kitchen light/);
  ui.select('config-field-entity-picker','light.kitchen');
  assert.equal(ui.get('config-field-entity').value,'light.kitchen');
  ui.input('config-field-entity','light.manual');
  assert.equal(picker.value,'');assert.equal(JSON.parse(ui.get('instance-json').value).entity,'light.manual');
});

test('single entity selection commits before refresh and replaces the previous choice',async t=>{
  const trackedEntities=[
    {entity_id:'light.kitchen',name:'Kitchen light',state:{usable:true,value:'off'}},
    {entity_id:'switch.boiler',name:'Boiler',state:{usable:true,value:'off'}}
  ];
  const ui=await setup(t,{trackedEntities,entityDomains:['light','switch','climate']});ui.create();
  const picker=ui.get('config-field-entity-picker');
  assert.equal(picker.multiple,false);
  ui.select(picker.id,'light.kitchen');ui.select(picker.id,'switch.boiler');
  await ui.polls[0]();await settle();
  assert.equal(picker.value,'switch.boiler');
  assert.equal(ui.get('config-field-entity').value,'switch.boiler');
  assert.equal(JSON.parse(ui.get('instance-json').value).entity,'switch.boiler');
  ui.get('save-instance').click();await settle();
  assert.equal(ui.writes[0].body.config.entity,'switch.boiler');
});


test('duplicate creation reports a visible actionable error and can recover without losing the draft',async t=>{
  const ui=await setup(t);ui.create();ui.input('instance-id','saved');ui.input('config-field-message','Keep rejected draft');
  ui.get('save-instance').click();await settle();
  const feedback=ui.get('instance-form-feedback');
  assert.equal(feedback.hidden,false);assert.equal(feedback.getAttribute('role'),'alert');assert.match(feedback.textContent,/already exists/);
  assert.equal(ui.get('config-field-message').value,'Keep rejected draft');assert.equal(ui.get('instance-id').disabled,false);
  ui.input('instance-id','another-demo');ui.get('save-instance').click();await settle();
  assert.equal(feedback.getAttribute('role'),'status');assert.match(feedback.textContent,/saved/);assert.ok(ui.instances.some(instance=>instance.id==='another-demo'));
});

test('new IDs are suggested and stale edits offer an explicit reload',async t=>{
  const ui=await setup(t);ui.get('create-instance').click();ui.select('instance-type','playground');
  assert.equal(ui.get('instance-id').value,'playground-1');
  ui.get('close-instance-editor').click();ui.d.querySelector('[data-select-instance="saved"]').click();
  ui.input('config-field-message','Stale draft');ui.instances[0].revision=2;ui.instances[0].config.message='External edit';
  ui.get('save-instance').click();await settle();
  assert.match(ui.get('instance-form-feedback').textContent,/changed since/);assert.equal(ui.get('reload-instance').hidden,false);
  ui.get('reload-instance').click();await settle();assert.equal(ui.get('config-field-message').value,'External edit');
});

test('external tuning refreshes an open slider and preserves unsaved edits',async t=>{
  const ui=await setup(t);
  ui.d.querySelector('[data-select-instance="saved"]').click();
  const poll=async()=>{for(const refresh of ui.polls)await refresh();await settle();};
  ui.instances[0].revision=2;ui.instances[0].config.brightness=61;
  await poll();
  assert.equal(ui.get('config-field-brightness').value,'61');
  assert.equal(ui.get('config-field-brightness-slider').value,'61');

  ui.input('config-field-brightness','65');
  ui.instances[0].revision=3;ui.instances[0].config.brightness=62;
  await poll();
  assert.equal(ui.get('config-field-brightness').value,'65');
  assert.equal(ui.get('config-field-brightness-slider').value,'65');
});

test('complete instance JSON loads a review draft and creates through the normal save action',async t=>{
  const ui=await setup(t);ui.get('import-instance').click();
  const json={id:'from-json',type:'playground',name:'Imported demo',room_name:'main',tags:['json'],enabled:true,slider_ranges:{brightness:{min:20,max:90}},config:{...copy(config),message:'From JSON',brightness:70}};
  ui.input('instance-import-json',JSON.stringify(json));ui.get('review-instance-import').click();
  assert.equal(ui.get('instance-import-panel').hidden,true);assert.equal(ui.get('instance-id').value,'from-json');
  assert.equal(ui.get('instance-use-json').checked,true);assert.equal(ui.writes.length,0,'import must wait for explicit creation');
  ui.get('save-instance').click();await settle();assert.equal(ui.writes.length,1);assert.equal(ui.writes[0].body.config.message,'From JSON');
  assert.equal(ui.writes[0].body.room_name,'main');assert.equal(ui.writes[0].body.expected_revision,0);
});

test('invalid and duplicate import JSON stays visible and never overwrites instances',async t=>{
  const ui=await setup(t);ui.get('import-instance').click();
  for(const text of ['{bad',JSON.stringify({id:'saved',type:'playground',config:{}}),JSON.stringify({id:'new-one',type:'unknown',config:{}})]){
    ui.input('instance-import-json',text);ui.get('review-instance-import').click();
    await settle();
    assert.equal(ui.get('instance-import-error').hidden,false);assert.equal(ui.get('instance-import-panel').hidden,false);assert.equal(ui.writes.length,0);
  }
});

test('saved instances link to YAML export and a YAML preview creates a copy with an assigned ID',async t=>{
  const ui=await setup(t);
  ui.d.querySelector('[data-edit-instance="saved"]').click();
  const link=ui.get('export-instance');
  assert.equal(link.hidden,false);
  assert.equal(link.getAttribute('href'),'/api/app-instances/saved/export');
  ui.get('import-instance').click();
  ui.input('instance-import-json','name: Room copy\ntype: playground');
  ui.get('review-instance-import').click();
  await settle();
  assert.equal(ui.get('instance-import-panel').hidden,true);
  assert.equal(ui.get('instance-id').value,'');
  assert.equal(ui.get('instance-id').required,false);
  assert.equal(ui.get('instance-enabled').checked,false);
  assert.equal(ui.writes.length,0);
  ui.get('save-instance').click();
  await settle();
  assert.equal(ui.writes.length,1);
  assert.equal(ui.writes[0].body.name,'Room copy');
  assert.deepEqual(ui.writes[0].body.tags,['one, two']);
  assert.deepEqual(ui.writes[0].body.config,config);
  assert.equal(ui.get('instance-id').value,'room-copy');
  assert.equal(link.getAttribute('href'),'/api/app-instances/room-copy/export');
});

test('action buttons share icon markup and accessible names across forms and generated controls',async t=>{
  const ui=await setup(t);ui.create();
  for(const button of ui.d.querySelectorAll('button')){
    if(button.matches('[data-view],.row-name'))continue;
    assert.ok(button.querySelector('svg'),`Missing icon: ${button.id||button.textContent}`);
    assert.ok(button.getAttribute('aria-label'),`Missing accessible label: ${button.id}`);
    assert.ok(button.title,`Missing tooltip: ${button.id}`);
    assert.equal(button.textContent.trim(),button.hasAttribute('data-icon-label')?button.getAttribute('aria-label'):'');
  }
});

test('app-owned timer and event pages use the same accessible icon actions',()=>{
  for(const app of ['simpletimeroff','eventservice']){
    const html=fs.readFileSync(path.join(__dirname,'../../apps',app,'ux/index.html'),'utf8');
    const dom=new JSDOM(html,{runScripts:'outside-only'});
    vm.runInContext(fs.readFileSync(path.join(assets,'icons.js'),'utf8'),dom.getInternalVMContext());
    for(const button of dom.window.document.querySelectorAll('button')){
      assert.ok(button.querySelector('svg'),app);assert.ok(button.getAttribute('aria-label'),app);assert.ok(button.title,app);assert.equal(button.textContent.trim(),'');
    }
    dom.window.close();
  }
});
