// With ./b run_sim running:
// NODE_PATH=<playwright node_modules> node internal/hasssim/testdata/browser-smoke.cjs [app URL] [sim URL] [screenshots]
const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const fs=require('node:fs/promises');
const path=require('node:path');

(async()=>{
  const [appURL='http://127.0.0.1:8081',simURL='http://127.0.0.1:8124',screenshots]=process.argv.slice(2);
  const browser=await chromium.launch({headless:true,channel:process.env.APPDGO_BROWSER_CHANNEL||'chrome',args:['--disable-gpu']});
  try{
    const context=await browser.newContext({viewport:{width:1440,height:1000}});
    if(process.env.APPDGO_ADMIN_PASSWORD)await context.setHTTPCredentials({username:'admin',password:process.env.APPDGO_ADMIN_PASSWORD});
    const sim=await context.newPage(),app=await context.newPage(),errors=[];
    for(const page of [sim,app])page.on('pageerror',error=>errors.push(error.message));
    await sim.goto(simURL);
    await sim.getByRole('heading',{name:'Your home, in simulation.'}).waitFor();
    await sim.waitForFunction(()=>document.getElementById('connection').textContent.includes('Simulator connected'));
    assert.ok(await sim.locator('[data-entity]').count()>=8);
    await app.goto(appURL);
    await app.waitForFunction(()=>document.getElementById('connection-phase').textContent==='Ready');
    assert.equal(await app.locator('#profile-name').textContent(),'Simulation');
    assert.equal(await app.locator('#simulator-link').getAttribute('href'),simURL);
    const kitchen=()=>sim.locator('[data-entity="light.kitchen"]');
    const kitchenRow=()=>app.locator('#entity-rows tr').filter({hasText:'light.kitchen'});
    await kitchen().getByRole('button',{name:'Off',exact:true}).click();
    await app.waitForFunction(()=>Array.from(document.querySelectorAll('#entity-rows tr')).some(row=>row.textContent.includes('light.kitchen')&&row.querySelector('.state-badge').textContent==='off'));
    // Event from simulator UI -> real SDK event callback -> service -> HA observation.
    await sim.locator('#event-type').fill('appdgo_activate');
    await sim.locator('#event-data').fill('{"source":"browser-smoke"}');
    await sim.getByRole('button',{name:'Fire event',exact:true}).click();
    await app.waitForFunction(()=>Array.from(document.querySelectorAll('#entity-rows tr')).some(row=>row.textContent.includes('light.kitchen')&&row.querySelector('.state-badge').textContent==='on'));
    await sim.waitForFunction(()=>Array.from(document.querySelectorAll('#event-log .event strong')).some(el=>el.textContent==='call_service'));
    // Command in AppDGo UI -> simulator device and live state.
    await kitchenRow().getByRole('button',{name:'Off',exact:true}).click();
    await sim.waitForFunction(()=>document.querySelector('[data-entity="light.kitchen"] .state').textContent.trim()==='off');
    const temp=()=>sim.locator('[data-entity="sensor.temperature"]');
    await temp().locator('input[name="state"]').fill('27.5');
    await temp().getByRole('button',{name:'Apply state',exact:true}).click();
    await app.waitForFunction(()=>Array.from(document.querySelectorAll('#entity-rows tr')).some(row=>row.textContent.includes('sensor.temperature')&&row.querySelector('.state-badge').textContent==='27.5'));
    await kitchen().locator('input[name="brightness"]').fill('97');
    await kitchen().getByRole('button',{name:'Apply state',exact:true}).click();
    await app.waitForFunction(async()=>{const data=await(await fetch('/api/snapshot')).json();return data.entities.some(e=>e.entity_id==='light.kitchen'&&e.state.attributes.brightness===97);});
    // Pending edits survive polling.
    await temp().locator('input[name="state"]').fill('29');
    await sim.waitForTimeout(1200);
    assert.equal(await temp().locator('input[name="state"]').inputValue(),'29');
    await temp().getByRole('button',{name:'Discard',exact:true}).click();
    await sim.waitForFunction(()=>document.querySelector('[data-entity="sensor.temperature"] input[name="state"]').value==='27.5');
    assert.equal(await temp().locator('input[name="state"]').inputValue(),'27.5');
    await sim.locator('[data-entity="binary_sensor.motion_hall"]').getByRole('button',{name:'Motion',exact:true}).click();
    await app.waitForFunction(()=>Array.from(document.querySelectorAll('#entity-rows tr')).some(row=>row.textContent.includes('binary_sensor.motion_hall')&&row.querySelector('.state-badge').textContent==='on'));
    // Filter, pause, resume, and invalid JSON feedback.
    await sim.locator('#listen-type').fill('custom.test');
    await sim.getByRole('button',{name:'Start listening',exact:true}).click();
    await sim.locator('#clear-events').click();
    await sim.locator('#event-type').fill('custom.test');
    await sim.getByRole('button',{name:'Fire event',exact:true}).click();
    await sim.locator('#event-log .event').waitFor();
    assert.equal(await sim.locator('#event-log .event').count(),1);
    await sim.getByRole('button',{name:'Stop listening',exact:true}).click();
    await sim.locator('#clear-events').click();
    await sim.getByRole('button',{name:'Fire event',exact:true}).click();
    await sim.waitForTimeout(300);
    assert.equal(await sim.locator('#event-log .event').count(),0);
    await sim.getByRole('button',{name:'Start listening',exact:true}).click();
    await sim.getByRole('button',{name:'Fire event',exact:true}).click();
    await sim.locator('#event-log .event').waitFor();
    await sim.locator('#event-data').fill('[]');
    await sim.getByRole('button',{name:'Fire event',exact:true}).click();
    assert.ok((await sim.locator('#notice').textContent()).includes('JSON object'));
    await sim.locator('#event-data').fill('{"source":"simulator-ui"}');
    await sim.locator('#listen-type').fill('*');
    await sim.getByRole('button',{name:'Start listening',exact:true}).click();
    await sim.locator('#event-type').fill('appdgo_activate');
    await sim.getByRole('button',{name:'Fire event',exact:true}).click();
    if(screenshots){await fs.mkdir(screenshots,{recursive:true});await sim.screenshot({path:path.join(screenshots,'simulator-desktop.png'),fullPage:true});await app.screenshot({path:path.join(screenshots,'appdgo-sim-desktop.png'),fullPage:true});}
    for(const page of [sim,app]){
      await page.setViewportSize({width:390,height:844});
      await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,`${page.url()} overflows mobile`);
    }
    if(screenshots){await sim.screenshot({path:path.join(screenshots,'simulator-mobile.png'),fullPage:true});await app.screenshot({path:path.join(screenshots,'appdgo-sim-mobile.png'),fullPage:true});}
    assert.deepEqual(errors,[]);
    console.log('Simulator browser checks passed: entities, commands, event round trip, JSON validation, filters/pause, saved edits, desktop/mobile.');
  }finally{await browser.close();}
})().catch(error=>{console.error(error);process.exit(1);});
