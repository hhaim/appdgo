const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const {test}=require('node:test');
const context=vm.createContext({});
vm.runInContext(fs.readFileSync(__dirname+'/static/slider-range.js','utf8')+';globalThis.rangeValidation=SliderRangeValidation;',context);
const definition={label:'Brightness',type:'integer',min:0,max:100,unit:'%'};
const validate=(min,max,value='60')=>context.rangeValidation.validate({min,max,value,definition});

test('instance ranges can exceed defaults and exclude the current value',()=>{
  for(const [min,max,value] of [['0','200','150'],['-100','1000','60'],['200','300','60'],['10.5','90.5','60']]) {
    assert.equal(validate(min,max,value),null);
  }
  const temperature={label:'Temperature',type:'number',min:16,max:30,unit:'°C'};
  assert.equal(context.rangeValidation.validate({min:'-20',max:'80',value:'50',definition:temperature}),null);
});

test('only invalid numbers and unordered endpoints fail range validation',()=>{
  for(const [min,max,field] of [['','100','min'],['0','','max'],['NaN','100','min'],['0','Infinity','max'],['60','60','max'],['90','10','max']]) {
    assert.equal(validate(min,max).field,field);
  }
});
