"use strict";
// Pure range validation shared by the range editor's field-level feedback.
const SliderRangeValidation = (() => {
  function validate({min,max,value,definition}) {
    const low=Number(min),high=Number(max),label=definition.label||"Slider";
    const format=number=>String(number)+(definition.unit==="%"?"%":definition.unit?" "+definition.unit:"");
    if(min===""||!Number.isFinite(low))return {field:"min",message:`Enter a valid minimum for ${label}.`};
    if(max===""||!Number.isFinite(high))return {field:"max",message:`Enter a valid maximum for ${label}.`};
    if(low<definition.min)return {field:"min",message:`${label} minimum cannot be below ${format(definition.min)}.`};
    if(low>definition.max)return {field:"min",message:`${label} minimum cannot exceed ${format(definition.max)}.`};
    if(high>definition.max)return {field:"max",message:`${label} maximum cannot exceed ${format(definition.max)}.`};
    if(high<definition.min)return {field:"max",message:`${label} maximum cannot be below ${format(definition.min)}.`};
    if(definition.type==="integer"&&!Number.isInteger(low))return {field:"min",message:`${label} minimum must be a whole number.`};
    if(definition.type==="integer"&&!Number.isInteger(high))return {field:"max",message:`${label} maximum must be a whole number.`};
    if(low>=high)return {field:"max",message:`${label} maximum must be greater than its minimum.`};
    if(value!==""&&(Number(value)<low||Number(value)>high))return {field:"value",message:`${label} value must be between ${format(low)} and ${format(high)}. Adjust the value or range.`};
    return null;
  }
  return {validate};
})();
