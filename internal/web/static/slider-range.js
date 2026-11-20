"use strict";
// Pure range validation shared by the range editor's field-level feedback.
const SliderRangeValidation = (() => {
  function validate({min,max,definition}) {
    const low=Number(min),high=Number(max),label=definition.label||"Slider";
    if(min===""||!Number.isFinite(low))return {field:"min",message:`Enter a valid minimum for ${label}.`};
    if(max===""||!Number.isFinite(high))return {field:"max",message:`Enter a valid maximum for ${label}.`};
    if(low>=high)return {field:"max",message:`${label} maximum must be greater than its minimum.`};
    return null;
  }
  return {validate};
})();
