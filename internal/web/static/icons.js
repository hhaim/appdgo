"use strict";
window.AppDGoIcons=(()=>{
  const paths={
    plus:'<path d="M12 5v14M5 12h14"/>',
    save:'<path d="M5 3h12l4 4v14H3V3h2zM7 3v6h10V3M7 21v-8h10v8"/>',
    download:'<path d="M12 3v12m-4-4 4 4 4-4M4 16v5h16v-5"/>',
    upload:'<path d="M12 15V3m-4 4 4-4 4 4M4 16v5h16v-5"/>',
    close:'<path d="m6 6 12 12M6 18 18 6"/>',
    restart:'<path d="M20 7v5h-5M20 12a8 8 0 1 0-2.4 5.7"/>',
    settings:'<path d="m9 3-.6 2.5-2 .9L4 5.7 2 9l1.9 1.8v2.4L2 15l2 3.3 2.4-.7 2 .9L9 21h4l.6-2.5 2-.9 2.4.7 2-3.3-1.9-1.8v-2.4L20 9l-2-3.3-2.4.7-2-.9L13 3z"/><circle cx="11" cy="12" r="3"/>',
    trash:'<path d="M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7M14 10v7"/>',
    chart:'<path d="M4 3v18h17M8 17v-5M13 17V7M18 17V4"/>',
    play:'<path d="m8 4 12 8-12 8z"/>',
    stop:'<rect x="5" y="5" width="14" height="14" rx="2"/>',
    clock:'<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
    lock:'<rect x="5" y="10" width="14" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/>',
    unlock:'<rect x="5" y="10" width="14" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 7.5-2"/>',
    moon:'<path d="M20.8 14.1A9 9 0 0 1 9.9 3.2a9 9 0 1 0 10.9 10.9Z"/>',
    sun:'<circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19m0-14-1.5 1.5m-11 11L5 19"/>',
    up:'<path d="M12 20V4m-6 6 6-6 6 6"/>',
    down:'<path d="M12 4v16m-6-6 6 6 6-6"/>',
    check:'<path d="m5 12 4 4L20 5"/>',
    send:'<path d="m3 3 18 9-18 9 4-9-4-9zM7 12h14"/>',
    power:'<path d="M12 3v9M6.4 5.8a9 9 0 1 0 11.2 0"/>',
    off:'<path d="M3 3l18 18M12 3v6M6 6a9 9 0 0 0 12 12M18 6a9 9 0 0 1 2.8 9"/>',
    code:'<path d="m8 5-6 7 6 7m8-14 6 7-6 7m-3-16-2 20"/>',
    help:'<circle cx="12" cy="12" r="9"/><path d="M9 9a3 3 0 0 1 6 0c0 2-3 2-3 5M12 17h.01"/>'
  };
  function svg(name){return `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${paths[name]||paths.help}</svg>`;}
  function set(button,name,label){
    const showLabel=button.hasAttribute("data-icon-label");
    if(!showLabel)button.classList.add("icon-button");
    if(name==="trash")button.classList.add("danger-button");
    button.dataset.icon=name;
    button.setAttribute("aria-label",label);
    button.title=label;
    button.innerHTML=svg(name);
    if(showLabel)button.append(label);
  }
  for(const button of document.querySelectorAll("button[data-icon]"))set(button,button.dataset.icon,button.getAttribute("aria-label")||button.title||button.textContent.trim());
  return {svg,set};
})();
