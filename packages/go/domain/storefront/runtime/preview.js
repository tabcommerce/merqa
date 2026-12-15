function scenariosFor(path) {
  if(/\/(?:pages|blogs|products|collections)\//.test(path))return ['','empty','filled','error'];
  if(/\/checkouts\/thank-you$/.test(path))return ['','verify-email','login-required','error'];
  if(/\/account(?:\/|$)/.test(path))return ['','signed-in','error','success'];
  if(/\/(?:checkout|checkouts\/pay)$/.test(path))return ['','filled','empty','error','success'];
  return ['','empty','filled','error'];
}
function safeReadForm(method, action, origin) {
  try { return method.toLowerCase() === 'get' && new URL(action, origin).origin === origin; }
  catch { return false; }
}
function cssUpdates(state,current,hrefs,origin,dependentResources=[]) {
  if (!state.css || state.css.base !== current || !/^[a-f0-9]{64}$/.test(current) || !/^[a-f0-9]{64}$/.test(state.version) || !Array.isArray(state.css.paths) || !state.css.paths.length) return null;
  // Lazy images, inline asset URLs and srcsets may be used again after eviction.
  // Their presence requires a fresh document, with every reference repinned.
  if(dependentResources.some(value=>value.includes('/__merqa/assets/')))return null;
  const wanted=new Set(state.css.paths),found=new Set(),updates=[];
  if([...wanted].some(path=>!/^assets\/[a-zA-Z0-9_./-]+\.css$/.test(path)||path.split('/').includes('..')))return null;
  for(let index=0;index<hrefs.length;index++) {
    let url;try{url=new URL(hrefs[index],origin);}catch{return null;}
    if(url.origin!==origin || !url.pathname.startsWith('/__merqa/assets/'))continue;
    const prefix=`/__merqa/assets/${current}/`;
    if(!url.pathname.startsWith(prefix)||url.search||url.hash)return null;
    const path='assets/'+url.pathname.slice(prefix.length);
    if(!path.endsWith('.css'))return null;
    if(wanted.has(path))found.add(path);
    updates.push({index,href:`${origin}/__merqa/assets/${state.version}/${path.slice(7)}`});
  }
  return found.size===wanted.size?updates:null;
}
if (typeof module === 'object' && module.exports) { module.exports = {safeReadForm,cssUpdates,scenariosFor}; }
else {
// Trusted preview controls are separate from the merchant's theme scripts.
window.__MERQA_PREVIEW__ = true;
(() => {
  const start = () => {
    const host = document.createElement('aside');
    const root = host.attachShadow({mode: 'closed'});
    const style = document.createElement('style');
    // A small pill in the corner that stays out of the theme's way; it folds down to a dot.
    style.textContent = [
      ':host{all:initial;position:fixed!important;left:16px!important;bottom:16px!important;z-index:2147483647!important;font:500 12px/1.2 ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif!important;color:#f5f5f4!important;-webkit-font-smoothing:antialiased}',
      '.bar{display:flex;align-items:center;gap:2px;height:36px;padding:0 4px 0 12px;border-radius:999px;background:rgba(20,20,19,.88);backdrop-filter:blur(12px);-webkit-backdrop-filter:blur(12px);box-shadow:0 8px 24px rgba(0,0,0,.25),0 0 0 1px rgba(255,255,255,.08)}',
      '.label{display:flex;align-items:center;gap:8px;padding-right:8px;white-space:nowrap}',
      '.dot{width:8px;height:8px;border-radius:50%;background:#4ade80;box-shadow:0 0 0 3px rgba(74,222,128,.2);flex:none}',
      ':host([data-state="paused"]) .dot{background:#facc15;box-shadow:0 0 0 3px rgba(250,204,21,.2)}',
      ':host([data-state="error"]) .dot{background:#f87171;box-shadow:0 0 0 3px rgba(248,113,113,.25)}',
      '.muted{color:#a8a29e}',
      'select{appearance:none;height:28px;max-width:150px;padding:0 24px 0 10px;border:0;border-radius:999px;background:rgba(255,255,255,.08) url("data:image/svg+xml,%3Csvg xmlns=%27http://www.w3.org/2000/svg%27 viewBox=%270 0 16 16%27 fill=%27none%27 stroke=%27%23d6d3d1%27 stroke-width=%271.6%27%3E%3Cpath d=%27m4 6 4 4 4-4%27/%3E%3C/svg%3E") right 8px center/12px no-repeat;color:inherit;font:inherit;cursor:pointer}',
      'select:hover,button:hover{background-color:rgba(255,255,255,.14)}',
      'option{color:#111}',
      'button{display:grid;place-items:center;width:28px;height:28px;padding:0;border:0;border-radius:50%;background:transparent;color:inherit;cursor:pointer}',
      'button svg{width:14px;height:14px}',
      'button:focus-visible,select:focus-visible{outline:2px solid #fff;outline-offset:1px}',
      '.sep{width:1px;height:16px;margin:0 4px;background:rgba(255,255,255,.14)}',
      '.handle{display:none;width:36px;height:36px;border-radius:50%;background:rgba(20,20,19,.88);box-shadow:0 8px 24px rgba(0,0,0,.25),0 0 0 1px rgba(255,255,255,.08)}',
      '.handle .dot{margin:auto}',
      ':host([data-folded]) .bar{display:none}',
      ':host([data-folded]) .handle{display:grid}',
      'output{position:absolute;left:0;bottom:44px;width:max-content;max-width:min(28rem,calc(100vw - 32px));max-height:40vh;overflow:auto;padding:10px 12px;border-radius:12px;background:#1c1917;color:#fecaca;box-shadow:0 8px 24px rgba(0,0,0,.3);white-space:pre-wrap;font-size:12px;line-height:1.5}',
      'output:empty{display:none}',
      '@media (max-width:480px){.label .muted{display:none}select{max-width:110px}}',
    ].join('');
    const svg = (paths) => `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${paths}</svg>`;
    const icons = {
      refresh: svg('<path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/>'),
      pause: svg('<rect x="7" y="5" width="3" height="14" rx="1"/><rect x="14" y="5" width="3" height="14" rx="1"/>'),
      play: svg('<path d="M8 5v14l11-7z"/>'),
      hide: svg('<path d="M5 12h14"/>'),
    };
    const button = (label, icon) => { const b = document.createElement('button'); b.type = 'button'; b.title = label; b.setAttribute('aria-label', label); b.innerHTML = icon; return b; };
    const panel = document.createElement('div'); panel.className = 'bar'; panel.setAttribute('role', 'toolbar'); panel.setAttribute('aria-label', 'Theme preview');
    const live = document.querySelector('meta[name="merqa-data"]')?.content === 'live';
    const label = document.createElement('span'); label.className = 'label';
    const dot = document.createElement('span'); dot.className = 'dot';
    const name = document.createElement('span'); name.textContent = 'Preview';
    const mode = document.createElement('span'); mode.className = 'muted'; mode.textContent = live ? 'Live data · Real cart' : 'Sample data';
    label.append(dot, name, mode);
    const pause = button('Pause auto-refresh', icons.pause);
    const refresh = button('Refresh now', icons.refresh);
    const fold = button('Hide preview bar', icons.hide);
    const separator = document.createElement('span'); separator.className = 'sep';
    const handle = document.createElement('button'); handle.type = 'button'; handle.className = 'handle'; handle.title = 'Show preview bar'; handle.setAttribute('aria-label', 'Show preview bar');
    handle.append(dot.cloneNode());
    const error = document.createElement('output'); error.setAttribute('role','status');
    const scenario = document.createElement('select'); scenario.setAttribute('aria-label','Sample scenario'); scenario.title = 'Sample scenario';
    for(const value of scenariosFor(location.pathname)){const option=document.createElement('option');option.value=value;option.textContent=value?`Sample: ${value.replaceAll('-',' ')}`:(live?'Live store':'Default');scenario.append(option);}
    scenario.value=new URL(location.href).searchParams.get('__merqa_scenario')||'';
    scenario.addEventListener('change',()=>{const url=new URL(location.href);if(scenario.value)url.searchParams.set('__merqa_scenario',scenario.value);else url.searchParams.delete('__merqa_scenario');location.assign(url.href);});
    panel.append(label,scenario,separator,refresh,pause,fold);root.append(style,panel,handle,error);document.documentElement.append(host);
    // Folded or not is remembered for this browser.
    const setFolded = (folded) => { host.toggleAttribute('data-folded', folded); try { localStorage.setItem('merqa.bar', folded ? 'folded' : 'open'); } catch {} };
    try { if (localStorage.getItem('merqa.bar') === 'folded') host.setAttribute('data-folded', ''); } catch {}
    fold.addEventListener('click', () => { setFolded(true); handle.focus(); });
    handle.addEventListener('click', () => { setFolded(false); fold.focus(); });
    // The status dot reports problems even when folded; the message shows beside the bar.
    new MutationObserver(() => { host.dataset.state = error.textContent ? 'error' : (host.dataset.state === 'paused' ? 'paused' : 'ok'); if (error.textContent && host.hasAttribute('data-folded')) error.hidden = true; else error.hidden = false; }).observe(error, {childList: true, characterData: true, subtree: true});
    handle.addEventListener('click', () => { error.hidden = false; });
    let apps, applying=false, paused=false, current=document.querySelector('meta[name="merqa-snapshot"]')?.content, pending;
    const reload = () => {try{sessionStorage.setItem('merqa.scroll',String(scrollY));}catch{}location.reload();};
    const applyCSS = async state => {
      const links=[...document.querySelectorAll('link[rel="stylesheet"]')];
      const resources=[...document.querySelectorAll('[src]:not(script),[srcset],[style]')].flatMap(el=>['src','srcset','style'].map(name=>el.getAttribute(name)||''));
      const changes=cssUpdates(state,current,links.map(link=>link.href),location.origin,resources);
      if(!changes || applying){reload();return;}
      applying=true;
      const staged=[];
      try {
        await Promise.all(changes.map(change=>new Promise((resolve,reject)=>{
          const original=links[change.index],link=original.cloneNode();
          const timer=setTimeout(()=>reject(new Error('stylesheet timeout')),5000);
          link.media='not all';link.href=change.href;
          link.onload=()=>{clearTimeout(timer);resolve();};link.onerror=()=>{clearTimeout(timer);reject(new Error('stylesheet unavailable'));};
          staged.push({original,link});original.after(link);
        })));
        if(paused || pending!==state.version){for(const pair of staged)pair.link.remove();if(!paused)reload();return;}
        for(const {original,link} of staged){link.media=original.media;original.remove();}
        current=state.version;pending=undefined;
        document.querySelector('meta[name="merqa-snapshot"]').content=current;
      } catch {for(const pair of staged)pair.link.remove();if(!paused)reload();}
      finally {applying=false;}
    };
    pause.addEventListener('click',()=>{paused=!paused;const text=paused?'Resume auto-refresh':'Pause auto-refresh';pause.title=text;pause.setAttribute('aria-label',text);pause.innerHTML=paused?icons.play:icons.pause;if(!error.textContent)host.dataset.state=paused?'paused':'ok';if(!paused&&pending)reload();});
    refresh.addEventListener('click',reload);
    let saved = NaN;
    try { saved = Number(sessionStorage.getItem('merqa.scroll')); sessionStorage.removeItem('merqa.scroll'); } catch {}
    if(Number.isFinite(saved))requestAnimationFrame(()=>scrollTo(0,saved));
    const stream=new EventSource('/__merqa/events');
    stream.addEventListener('state',event=>{
      let state;
      try { state = JSON.parse(event.data); } catch { return; }
      if(!state || typeof state !== 'object') return;
      if(state.status==='invalid'){error.textContent='Current changes are not applied.\n'+(state.issues||[]).map(i=>[i.path,i.pointer,i.message].filter(Boolean).join(': ')).join('\n');return;}
      if(state.status==='stopped'){error.textContent='Preview stopped.';stream.close();return;}
      if(state.status==='ready'){
        error.textContent='';
        // App extensions changed (an --app-extension edit, or the store's apps): pages render them, so reload.
        if(apps===undefined)apps=state.apps||'';
        else if((state.apps||'')!==apps){apps=state.apps||'';pending=state.version||current||'apps';if(!paused)reload();return;}
        if(current&&state.version!==current){pending=state.version;if(!paused)applyCSS(state);}
        else if(!current){reload();}
      }
    });
    stream.onerror=()=>{error.textContent='Preview connection interrupted. Reconnecting…';};
    addEventListener('pagehide',()=>stream.close(),{once:true});
    // Forms the theme handles in script (the cart's coupon form) are left to it; any other write form is stopped.
    document.addEventListener('submit',event=>{if(event.defaultPrevented||safeReadForm(event.target.method,event.target.action,location.origin))return;event.preventDefault();error.textContent='Preview forms do not send. No transaction was submitted.';});
    document.addEventListener('click',event=>{
      const link=event.target.closest?.('a[href]');if(!link)return;
      const target=new URL(link.href,location.href);
      if(target.origin!==location.origin&&!confirm('This link leaves the local preview. Continue?'))event.preventDefault();
    },true);
  };
  if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',start,{once:true});else start();
})();

}
