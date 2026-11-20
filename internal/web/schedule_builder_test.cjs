const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const {test}=require('node:test');
const context=vm.createContext({});
vm.runInContext(fs.readFileSync(__dirname+'/static/schedule-builder.js','utf8')+';globalThis.windows=ScheduleWindows;',context);
const {toRule,fromRule,presetRules}=context.windows;
const plain=value=>JSON.parse(JSON.stringify(value));

test('weekly windows preserve mode and wrap midnight and Saturday to Sunday',()=>{
  assert.deepEqual(plain(toRule(7,'23:30',90,'night')),{
    start:{d:7,t:'23:30'},end:{d:1,t:'01:00'},mode:'night'
  });
  assert.deepEqual(plain(fromRule(toRule(1,'10:00:30',0.5,'short'))),{
    day:1,start:'10:00:30',duration:0.5,mode:'short'
  });
  for(let day=1;day<=7;day++)for(const duration of [1,60,1440,2000,10079]){
    const window={day,start:'21:45',duration,mode:'custom value'};
    assert.deepEqual(plain(fromRule(toRule(day,window.start,duration,window.mode))),window);
  }
});

test('invalid windows and calendar templates cannot silently change to weekly rules',()=>{
  for(const args of [[0,'10:00',60,'x'],[8,'10:00',60,'x'],[1,'25:00',60,'x'],[1,'10:00',0,'x'],[1,'10:00',-1,'x'],[1,'10:00',10080,'x'],[1,'10:00',NaN,'x']])assert.throws(()=>toRule(...args));
  assert.throws(()=>fromRule({start:{d:0,t:'10:00'},end:{d:0,t:'12:00'}}));
});

test('common day groups expand to ordinary ordered rules with the same string value',()=>{
  for(const [preset,days] of Object.entries({all:[1,2,3,4,5,6,7],except_shabbat:[1,2,3,4,5,6],workweek:[1,2,3,4,5],weekend:[6,7]})) {
    const rules=plain(presetRules(preset,'08:15',75,'morning mode'));
    assert.deepEqual(rules.map(rule=>rule.start.d),days);
    for(const rule of rules){assert.equal(rule.start.t,'08:15');assert.equal(rule.end.t,'09:30');assert.equal(rule.mode,'morning mode');assert.notEqual(rule.start.d,0);}
  }
  assert.throws(()=>presetRules('unknown','08:00',60,'test'));
  assert.throws(()=>presetRules('all','08:00',0,'test'));
});
