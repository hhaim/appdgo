"use strict";
// Calendar-free conversion between local weekly windows and Schedule@1 rules.
// DST and actual scheduling remain the runtime's responsibility.
const ScheduleWindows = (() => {
  const daySeconds=86400,weekSeconds=7*daySeconds;
  function seconds(time) {
    const match=/^([01]\d|2[0-3]):([0-5]\d)(?::([0-5]\d))?$/.exec(time);
    if(!match)throw new Error("Choose a valid start time.");
    return Number(match[1])*3600+Number(match[2])*60+Number(match[3]||0);
  }
  function toRule(day,start,duration,mode) {
    const length=Math.round(Number(duration)*60);
    if(!Number.isInteger(day)||day<1||day>7||!Number.isFinite(length)||length<1||length>=weekSeconds)throw new Error("Duration must be at least one second and less than one week.");
    const end=seconds(start)+length,clock=end%daySeconds;
    const pad=value=>String(value).padStart(2,"0");
    const time=pad(Math.floor(clock/3600))+":"+pad(Math.floor(clock%3600/60))+(clock%60?":"+pad(clock%60):"");
    return {start:{d:day,t:start},end:{d:(day-1+Math.floor(end/daySeconds))%7+1,t:time},mode};
  }
  function fromRule(rule) {
    const day=rule.start.d,endDay=rule.end.d;
    if(!Number.isInteger(day)||day<1||day>7||!Number.isInteger(endDay)||endDay<1||endDay>7)throw new Error("Calendar rules use the advanced JSON editor.");
    const duration=((endDay-day)*daySeconds+seconds(rule.end.t)-seconds(rule.start.t)+weekSeconds)%weekSeconds;
    if(!duration)throw new Error("A time window cannot have zero duration.");
    return {day,start:rule.start.t,duration:duration/60,mode:rule.mode??"default"};
  }
  function presetRules(preset,start,duration,mode) {
    const groups={all:[1,2,3,4,5,6,7],except_shabbat:[1,2,3,4,5,6],workweek:[1,2,3,4,5],weekend:[6,7]};
    const days=groups[preset];
    if(!days)throw new Error("Choose a schedule day group.");
    return days.map(day=>toRule(day,start,duration,mode));
  }
  return {toRule,fromRule,presetRules};
})();
