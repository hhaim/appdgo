"use strict";
const InstanceJSON=(()=>{
  function parse(text,types){
    const value=JSON.parse(text);
    if(!value||typeof value!=="object"||Array.isArray(value))throw new Error("Instance JSON must be an object.");
    const allowed=["id","type","name","room_name","tags","enabled","schema_version","slider_ranges","config"];
    for(const key of Object.keys(value))if(!allowed.includes(key))throw new Error(`Unknown instance field: ${key}. Import creates a new instance; omit revision fields.`);
    if(typeof value.id!=="string"||!/^[a-z][a-z0-9_-]{0,63}$/.test(value.id))throw new Error("Provide an instance id: lowercase letters, numbers, hyphens or underscores; start with a letter.");
    const type=types.find(type=>type.id===value.type);if(!type)throw new Error("Choose a registered app type in the JSON type field.");
    if(value.name!==undefined&&(typeof value.name!=="string"||!value.name.trim()))throw new Error("Instance name must be a nonempty string.");
    if(value.room_name!==undefined&&typeof value.room_name!=="string")throw new Error("room_name must be a string.");
    if(value.tags!==undefined&&(!Array.isArray(value.tags)||value.tags.some(tag=>typeof tag!=="string")))throw new Error("tags must be an array of strings.");
    if(value.enabled!==undefined&&typeof value.enabled!=="boolean")throw new Error("enabled must be true or false.");
    if(value.schema_version!==undefined&&value.schema_version!==type.schema_version)throw new Error("The schema_version does not match this app type.");
    for(const key of ["config","slider_ranges"])if(value[key]!==undefined&&(!value[key]||typeof value[key]!=="object"||Array.isArray(value[key])))throw new Error(`${key} must be an object.`);
    return {...value,name:value.name||type.name,room_name:value.room_name||"",tags:value.tags||[],enabled:value.enabled??true,config:value.config||{},slider_ranges:value.slider_ranges||{}};
  }
  return {parse};
})();
