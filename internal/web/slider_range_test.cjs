const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const {test}=require('node:test');
const context=vm.createContext({});
vm.runInContext(fs.readFileSync(__dirname+'/static/slider-range.js','utf8')+';globalThis.rangeValidation=SliderRangeValidation;',context);
const definition={label:'Brightness',type:'integer',min:0,max:100,unit:'%'};
const validate=(min,max,value='60')=>context.rangeValidation.validate({min,max,value,definition});

test('brightness max 200 reports the maximum field and the real app limit',()=>{
  const error=validate('0','200');
  assert.equal(error.field,'max');
  assert.equal(error.message,'Brightness maximum cannot exceed 100%.');
  assert.equal(validate('20','80'),null);
  assert.equal(validate('0','100'),null);
  assert.equal(validate('0','100','0'),null);
});

test('invalid bounds, incomplete input and excluded values identify their own field',()=>{
  for(const [min,max,value,field] of [
    ['-1','100','60','min'],['0','101','60','max'],['','100','60','min'],
    ['0','','60','max'],['10.5','90','60','min'],['10','90.5','60','max'],
    ['70','90','60','value'],['60','60','60','max'],['90','10','60','max']
  ])assert.equal(validate(min,max,value).field,field);
});
