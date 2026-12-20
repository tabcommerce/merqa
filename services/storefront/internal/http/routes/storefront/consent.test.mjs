import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { readFileSync } from 'node:fs'

test('visitor choices gate analytics and marketing independently', () => {
  const source = ['consent-read.js','consent.js'].map(n=>readFileSync(new URL(n,import.meta.url),'utf8')).join('\n')
  const jar = new Map(), emitted = []
  const document = {
    querySelector: () => ({content:'required',dataset:{store:'9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1',market:'de'}}),
    addEventListener(){}, dispatchEvent(e){emitted.push(e.type)},
    get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
    set cookie(v){const pair=v.split(';')[0], i=pair.indexOf('='); if(v.includes('Max-Age=0;')) jar.delete(pair.slice(0,i)); else jar.set(pair.slice(0,i),pair.slice(i+1))},
  }
  const window={location:{protocol:'https:'},navigator:{},addEventListener(){}}
  vm.runInNewContext(source,{window,document,CustomEvent:class {constructor(type){this.type=type}}})
  const api=window.MerqaConsent
  assert.deepEqual({...api.get()},{mode:'required',decided:false,analytics:false,marketing:false})
  api.set({analytics:true,marketing:false})
  assert.equal(api.get().analytics,true)
  assert.equal(api.get().marketing,false)
  api.set({analytics:false,marketing:true})
  assert.equal(api.get().marketing,true)
  assert.equal(api.get().analytics,false)
  window.navigator.globalPrivacyControl=true
  assert.equal(api.get().marketing,false)
  api.set({analytics:false,marketing:false})
  assert.equal(api.get().decided,true)
  assert.ok(emitted.includes('merqa:consent-change'))
})

test('required controls accept, equally reject, reopen and remove optional data on the same page', () => {
  const sources = name => readFileSync(new URL(name,import.meta.url),'utf8')
  const events = new Map(), jar = new Map(), requests = []
  const node = (tag) => ({
    tag, dataset:{}, children:[], listeners:{}, style:{},
    appendChild(n){ this.children.push(n) },
    setAttribute(){}, addEventListener(type,fn){ this.listeners[type]=fn },
    querySelector(sel){ return this.children.find(n=>n.tag===sel) },
    show(){this.open=true}, close(){this.open=false}, focus(){this.focused=true},
  })
  const store = () => {
    const data=new Map()
    return {get length(){return data.size}, key:i=>Array.from(data.keys())[i],
      getItem:k=>data.get(k),setItem:(k,v)=>data.set(k,v),removeItem:k=>data.delete(k)}
  }
  const host=node('div'),head=node('head')
  const document={head,documentElement:{lang:'en',style:{setProperty(){}}},createElement:node,
    querySelector:sel=>sel.startsWith('meta')?{content:'required',dataset:{store:'store',market:'de'}}:sel==='[data-merqa-consent-entry]'?null:host,
    addEventListener(type,fn){events.set(type,[...(events.get(type)||[]),fn])},
    dispatchEvent(e){for(const fn of events.get(e.type)||[]) fn(e)},
    get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
    set cookie(s){const [key,value]=s.split(';')[0].split('=');if(s.includes('Max-Age=0;'))jar.delete(key);else jar.set(key,value)},
  }
  const deleted=[]
  const w={location:new URL('https://shop.test/de/'),navigator:{},localStorage:store(),sessionStorage:store(),indexedDB:{deleteDatabase:name=>deleted.push(name)},
    fetch:async (url)=>{requests.push(url);return {ok:true}},BroadcastChannel:class{constructor(){throw Error('disabled')}}}
  const ctx=vm.createContext({window:w,document,URL,CustomEvent:class{constructor(type,opts){this.type=type;this.detail=opts?.detail}}})
  vm.runInContext(sources('./consent-read.js')+sources('./consent.js'),ctx)
  document.dispatchEvent({type:'DOMContentLoaded'})
  assert.equal(head.children[0].src,'/__merqa/consent-controls.js')
  vm.runInContext(sources('./consent-controls.js'),ctx)
  const find=(n,text)=>n.textContent===text?n:n.children?.map(c=>find(c,text)).find(Boolean)
  const [control,dialog]=host.children,click=text=>find(dialog,text).listeners.click()
  assert.equal(dialog.open,true)
  click('Reject all')
  assert.equal(w.MerqaConsent.get().decided,true)
  assert.equal(w.MerqaConsent.get().analytics,false)
  control.listeners.click()
  assert.equal(dialog.open,true)
  click('Accept all')
  assert.equal(w.MerqaConsent.get().marketing,true)
  for(const k of ['merqa_visit','merqa_attribution','merqa:recent','merqa-popup:n','merqa-market-preference-until'])w.localStorage.setItem(k,'x')
  w.sessionStorage.setItem('merqa_gtm_purchase_7','1')
  jar.set('_fbp','old');jar.set('_fbc','old');jar.set('merqa_attribution','old')
  deleted.length=0
  control.listeners.click();click('Reject all')
  assert.deepEqual(deleted,['merqa_gtm_purchases'])
  assert.equal(w.localStorage.length,0)
  assert.equal(w.sessionStorage.getItem('merqa_gtm_purchase_7'),undefined)
  for (const k of ['merqa_attribution','_fbp','_fbc']) assert.equal(jar.has(k),false)
  assert.equal(control.focused,true)
  assert.equal(requests.filter(url=>url.includes('event=shown')).length,3)
  assert.equal(requests.filter(url=>url.includes('event=rejected')).length,2)
  assert.equal(requests.filter(url=>url.includes('event=accepted')).length,1)
  assert.ok(requests.includes('/__merqa/consent-withdraw'))
})

// The checkout, receipt and account shells in a market that does not ask: no panel on arrival; the page's
// privacy control opens the choices in full, showing what is on, and one click opts out.
test('platform controls let a shopper opt out where the market does not ask', () => {
  const sources = name => readFileSync(new URL(name,import.meta.url),'utf8')
  const events = new Map(), jar = new Map(), requests = []
  const node = (tag) => ({
    tag, dataset:{}, children:[], listeners:{}, style:{},
    appendChild(n){ this.children.push(n) },
    setAttribute(){}, addEventListener(type,fn){ this.listeners[type]=fn },
    querySelector(sel){ return this.children.find(n=>n.tag===sel) },
    show(){this.open=true}, close(){this.open=false}, focus(){this.focused=true},
  })
  const host=node('div'),head=node('head')
  const document={head,documentElement:{lang:'en',style:{setProperty(){}}},createElement:node,
    querySelector:sel=>sel.startsWith('meta')?{content:'legacy',dataset:{store:'store',market:'us'}}:sel==='[data-merqa-consent-entry]'?null:host,
    addEventListener(type,fn){events.set(type,[...(events.get(type)||[]),fn])},
    dispatchEvent(e){for(const fn of events.get(e.type)||[]) fn(e)},
    get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
    set cookie(s){const [key,value]=s.split(';')[0].split('=');if(s.includes('Max-Age=0;'))jar.delete(key);else jar.set(key,value)},
  }
  const w={location:new URL('https://shop.test/us/checkout/'),navigator:{},fetch:async (url)=>{requests.push(url);return {ok:true}}}
  const ctx=vm.createContext({window:w,document,URL,CustomEvent:class{constructor(type,opts){this.type=type;this.detail=opts?.detail}}})
  vm.runInContext(sources('./consent-read.js')+sources('./consent.js'),ctx)
  document.dispatchEvent({type:'DOMContentLoaded'})
  assert.equal(head.children.length,0,'nothing is asked on arrival')
  const control=host.children[0]
  assert.equal(control.textContent,'Privacy settings')
  control.listeners.click()
  assert.equal(head.children[0].src,'/__merqa/consent-controls.js')
  vm.runInContext(sources('./consent-controls.js'),ctx)
  const find=(n,text)=>n.textContent===text?n:n.children?.map(c=>find(c,text)).find(Boolean)
  const dialog=host.children[1]
  const switches=[]
  ;(function walk(n){ if(n.tag==='input')switches.push(n); n.children?.forEach(walk) })(dialog)
  assert.equal(dialog.open,true)
  assert.deepEqual(switches.map(i=>[i.checked,i.disabled]),[[true,false],[true,false]],'both switches show on')
  assert.notEqual(find(dialog,'Save choices').style.display,'none','the choices open in full')
  assert.equal(dialog.children.find(n=>n.tag==='p').hidden,true,'the asking sentence is not shown')
  find(dialog,'Reject all').listeners.click()
  assert.deepEqual({...w.MerqaConsent.get()},{mode:'legacy',decided:true,analytics:false,marketing:false})
  assert.ok(requests.includes('/__merqa/consent-withdraw'))
  control.listeners.click()
  assert.deepEqual(switches.map(i=>i.checked),[false,false])
})

test('a failed withdrawal retries on reconnection without restoring permission', async () => {
 const store='s', key='merqa-consent-withdraw-'+store, memory=new Map(),listeners={}
 let succeed=false,attempts=0, savedCookie=''
 const w={location:new URL('https://shop.test/'), navigator:{},addEventListener:(type,fn)=>listeners[type]=fn,
  sessionStorage:{getItem:k=>memory.get(k),setItem:(k,v)=>memory.set(k,v),removeItem:k=>memory.delete(k)},
  fetch:async url=>{if(url.includes('withdraw')){attempts++;return {ok:succeed}}return {ok:true}}}
 const doc={querySelector:()=>({content:'required',dataset:{store}}),addEventListener(){},dispatchEvent(){},
  get cookie(){return savedCookie},set cookie(s){if(s.startsWith('__Host-merqa_consent='))savedCookie=s.split(';')[0]}}
 vm.runInNewContext(['consent-read.js','consent.js'].map(n=>readFileSync(new URL(n,import.meta.url),'utf8')).join('\n'),{window:w,document:doc,URL,CustomEvent:class{}})
 w.MerqaConsent.set({analytics:false,marketing:false});await new Promise(r=>setImmediate(r))
 assert.equal(memory.get(key),'1');assert.equal(w.MerqaConsent.get().marketing,false)
 succeed=true;listeners.online();await new Promise(r=>setImmediate(r))
 assert.equal(attempts,2);assert.equal(memory.has(key),false);assert.equal(w.MerqaConsent.get().marketing,false)
})

test('Meta reads click IDs only with marketing and GTM needs both grants', () => {
 const jar=new Map([['merqa_tracking','granted']]),frames=[],listeners={}
 const doc={currentScript:{src:'https://shop.test/__merqa/analytics.js?meta=1'},
  querySelector:s=>s.includes('merqa-consent')?{content:'required',dataset:{store:'store',market:'de'}}:s.includes('merqa-tag-enabled')?{}:null,
  get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
  set cookie(line){const [k,v]=line.split(';')[0].split('=');if(v)jar.set(k,v);else jar.delete(k)},
  addEventListener:(type,fn)=>(listeners[type]||=[]).push(fn),
  dispatchEvent(e){for(const fn of listeners[e.type]||[])fn(e)},
  body:{appendChild:f=>frames.push(f)},createElement:()=>({setAttribute(){},remove(){frames.pop()}})}
 const w={location:new URL('https://shop.test/?fbclid=AbC'),navigator:{},crypto:{getRandomValues:a=>a.fill(42)},addEventListener(){}}
 const ctx=vm.createContext({window:w,document:doc,URL,Uint32Array,CustomEvent:class{constructor(type){this.type=type}}})
 for(const name of ['./consent-read.js','./consent.js','./meta-ids.js','./google-tag.js']) vm.runInContext(readFileSync(new URL(name,import.meta.url),'utf8'),ctx)
 const choice=(analytics,marketing)=>w.MerqaConsent.set({analytics,marketing})
 assert.equal(frames.length,0);assert.equal(jar.has('_fbp'),false)
 choice(true,false);assert.equal(jar.has('_fbc'),false);assert.equal(frames.length,0)
 choice(false,true);assert.match(jar.get('_fbc'),/\.AbC$/);assert.ok(jar.get('_fbp'));assert.equal(frames.length,0)
 choice(true,true);assert.equal(frames[0].src,'/__merqa/google-tag-frame?market=de')
 choice(false,false);assert.equal(frames.length,0);assert.equal(jar.has('_fbp')||jar.has('_fbc'),false)
 w.__merqaGPC=true;choice(true,true);assert.equal(frames.length,0);assert.equal(w.MerqaConsent.get().marketing,false)
})

// A market that does not ask before tracking (storefront-consent.md "Two kinds of market").
test('a market that does not ask allows both purposes until the shopper opts out, at once and for good', () => {
 const store='9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1'
 const jar=new Map(),frames=[],listeners={},posts=[]
 const doc={currentScript:{src:'https://shop.test/__merqa/analytics.js?meta=1'},
  querySelector:s=>s.includes('merqa-consent')?{content:'legacy',dataset:{store,market:'us'}}:s.includes('merqa-tag-enabled')?{}:null,
  get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
  set cookie(line){const [k,v]=line.split(';')[0].split('=');if(v)jar.set(k,v);else jar.delete(k)},
  addEventListener:(type,fn)=>(listeners[type]||=[]).push(fn),
  dispatchEvent(e){for(const fn of listeners[e.type]||[])fn(e)},
  body:{appendChild:f=>frames.push(f)},createElement:()=>({setAttribute(){},remove(){frames.pop()}})}
 const w={location:new URL('https://shop.test/?fbclid=AbC'),navigator:{},crypto:{getRandomValues:a=>a.fill(42)},addEventListener(){},
  fetch:(url,init)=>{posts.push([url,init?.method]);return Promise.resolve({ok:true})}}
 const ctx=vm.createContext({window:w,document:doc,URL,Uint32Array,CustomEvent:class{constructor(type,init){this.type=type;this.detail=init?.detail}}})
 const load=()=>{for(const name of ['./consent-read.js','./consent.js','./meta-ids.js','./google-tag.js']) vm.runInContext(readFileSync(new URL(name,import.meta.url),'utf8'),ctx)}
 load()
 // No choice yet: both are allowed, nothing is written as a choice, and the tag frame and Meta identifiers start.
 assert.deepEqual({...w.MerqaConsent.get()},{mode:'legacy',decided:false,analytics:true,marketing:true})
 assert.equal(jar.has('__Host-merqa_consent'),false)
 assert.equal(frames[0]?.src,'/__merqa/google-tag-frame?market=us')
 assert.ok(jar.get('_fbp'));assert.match(jar.get('_fbc'),/\.AbC$/)
 // Opting out stops both on this page, records the choice and takes back pending marketing.
 w.MerqaConsent.set({analytics:false,marketing:false})
 assert.deepEqual({...w.MerqaConsent.get()},{mode:'legacy',decided:true,analytics:false,marketing:false})
 assert.equal(frames.length,0);assert.equal(jar.has('_fbp')||jar.has('_fbc'),false)
 assert.match(jar.get('__Host-merqa_consent'),new RegExp('^v1\\.'+store+'\\.00\\.\\d+$'))
 assert.ok(posts.some(([url,method])=>url==='/__merqa/consent-withdraw'&&method==='POST'))
 // The next page of the same browser reads the stored opt-out.
 delete w.MerqaConsent;delete w.MerqaGoogleConsent;delete w.MerqaMetaConsent;for(const type in listeners)delete listeners[type]
 load()
 assert.deepEqual({...w.MerqaConsent.get()},{mode:'legacy',decided:true,analytics:false,marketing:false})
 assert.equal(frames.length,0);assert.equal(jar.has('_fbp'),false)
 // Opting out of marketing alone keeps analytics; opting back in starts the frame again.
 w.MerqaConsent.set({analytics:true,marketing:false})
 assert.deepEqual({...w.MerqaConsent.get()},{mode:'legacy',decided:true,analytics:true,marketing:false});assert.equal(frames.length,0)
 w.MerqaConsent.set({analytics:true,marketing:true})
 assert.equal(frames.length,1);assert.ok(jar.get('_fbp'))
})

// The opt-out has no end date there. The server stores the record again on every visit (consent_test.go);
// the script must not, because a cookie a script writes is cut to seven days by some browsers.
test('where the market does not ask a choice never ages out, and the script leaves a stored choice alone', async () => {
 const store='9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1',day=86400,now=Math.floor(Date.now()/1000)
 const visit=(mode,cookies,https=true)=>{
  const jar=new Map(cookies),written=[],posts=[]
  const doc={currentScript:{src:'https://shop.test/__merqa/consent.js'},
   querySelector:s=>s.includes('merqa-consent')?{content:mode,dataset:{store,market:'us'}}:null,
   get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
   set cookie(line){const [k,v]=line.split(';')[0].split('=');written.push(line);if(v)jar.set(k,v);else jar.delete(k)},
   addEventListener(){},dispatchEvent(){}}
  const w={location:new URL((https?'https':'http')+'://shop.test/'),navigator:{},addEventListener(){},
   fetch:(url,init)=>{let done;const answer=new Promise(r=>{done=r});posts.push({url,init,cookie:doc.cookie,done:()=>done({ok:true})});return url.startsWith('/__merqa/consent-keep')?answer:Promise.resolve({ok:true})}}
  const ctx=vm.createContext({window:w,document:doc,URL,CustomEvent:class{constructor(type,init){this.type=type;this.detail=init?.detail}}})
  for(const name of ['./consent-read.js','./consent.js']) vm.runInContext(readFileSync(new URL(name,import.meta.url),'utf8'),ctx)
  return {state:{...w.MerqaConsent.get()},written,jar,w,posts,keeps:()=>posts.filter(p=>p.url.startsWith('/__merqa/consent-keep'))}
 }
 const key='__Host-merqa_consent',tick=()=>new Promise(r=>setImmediate(r))
 // An opt-out from 181 days, 500 days and ten years ago still holds; the page writes nothing and asks nothing.
 for(const age of [1,181,500,3650]) for(const [bits,a,m] of [['00',false,false],['10',true,false],['01',false,true],['11',true,true]]) {
  const v=visit('legacy',[[key,['v1',store,bits,now-age*day].join('.')]])
  assert.deepEqual(v.state,{mode:'legacy',decided:true,analytics:a,marketing:m},bits+' after '+age+' days')
  assert.deepEqual(v.written.filter(l=>l.startsWith(key)||l.startsWith('merqa_tracking')),[],'the script does not rewrite a stored choice')
  assert.equal(v.keeps().length,0)
 }
 let v=visit('legacy',[['merqa_tracking','denied']])
 assert.equal(v.state.marketing,false);assert.deepEqual(v.written.filter(l=>l.startsWith('merqa_tracking')),[])
 // An unreadable record allows nothing, as before.
 for(const bad of ['v1.other.00.'+now,'v1.'+store+'.00.'+(now+3600),'v1.'+store+'.00.0','v2.'+store+'.00.'+now,'v1.'+store+'.0.'+now])
  assert.deepEqual(visit('legacy',[[key,bad],['merqa_tracking','granted']]).state,{mode:'legacy',decided:false,analytics:false,marketing:false},bad)
 // A new choice takes effect at once from the script's own record, then the server is asked to store it.
 v=visit('legacy',[[key,'v1.'+store+'.11.'+(now-500*day)]])
 v.w.MerqaConsent.set({analytics:true,marketing:false})
 assert.deepEqual({...v.w.MerqaConsent.get()},{mode:'legacy',decided:true,analytics:true,marketing:false})
 assert.deepEqual(v.written.slice(0,2).map(l=>l.replace(/\.\d+;/,'.T;')),[key+'=v1.'+store+'.10.T; Max-Age='+400*day+'; Path=/; SameSite=Lax; Secure','merqa_tracking=denied; Max-Age='+400*day+'; Path=/; SameSite=Lax; Secure'])
 let keeps=v.keeps()
 assert.equal(keeps.length,1);assert.equal(keeps[0].url,'/__merqa/consent-keep?market=us')
 assert.deepEqual({...keeps[0].init},{method:'POST',credentials:'same-origin',keepalive:true,referrerPolicy:'no-referrer'})
 assert.match(keeps[0].cookie,new RegExp(key+'=v1\\.'+store+'\\.10\\.'),'the request carries the new record')
 // The shopper changes their mind before the answer arrives: one request at a time, and the late answer
 // (which stores the older record again) never wins over the newer choice.
 v.w.MerqaConsent.set({analytics:false,marketing:false})
 assert.equal(v.keeps().length,1,'no second request while one is open')
 const newer=v.jar.get(key);assert.match(newer,/\.00\.\d+$/)
 v.jar.set(key,keeps[0].cookie.match(new RegExp(key+'=([^;]+)'))[1]);v.jar.set('merqa_tracking','denied')
 keeps[0].done();await tick()
 assert.equal(v.jar.get(key),newer,'the newer choice is put back')
 assert.deepEqual({...v.w.MerqaConsent.get()},{mode:'legacy',decided:true,analytics:false,marketing:false})
 keeps=v.keeps();assert.equal(keeps.length,2,'and the server is asked again for it')
 assert.ok(keeps[1].cookie.includes(key+'='+newer))
 keeps[1].done();await tick()
 assert.equal(v.keeps().length,2);assert.equal(v.jar.get(key),newer)
 // Afterwards a further choice starts a new request; a failed one changes nothing and does not block the next.
 v.w.fetch=()=>Promise.reject(new Error('offline'))
 v.w.MerqaConsent.set({analytics:true,marketing:true});await tick()
 assert.equal(v.w.MerqaConsent.get().marketing,true)
 // Plain HTTP (development) uses the unprefixed name and no Secure.
 v=visit('legacy',[],false);v.w.MerqaConsent.set({analytics:false,marketing:false})
 assert.match(v.written[0],new RegExp('^merqa_consent=v1\\.'+store+'\\.00\\.\\d+; Max-Age='+400*day+'; Path=/; SameSite=Lax$'))
 // Where the market asks nothing changes: 180 days from the decision; the server is asked the same way.
 v=visit('required',[[key,'v1.'+store+'.11.'+(now-179*day)]])
 assert.equal(v.state.marketing,true);assert.deepEqual(v.written,[])
 v=visit('required',[[key,'v1.'+store+'.11.'+(now-181*day)]])
 assert.deepEqual(v.state,{mode:'required',decided:false,analytics:false,marketing:false});assert.deepEqual(v.written,[])
 v.w.MerqaConsent.set({analytics:false,marketing:false})
 assert.ok(v.written.slice(0,2).every(l=>l.includes('Max-Age='+180*day+';')),'a choice where the market asks keeps 180 days')
 assert.equal(v.keeps().length,1)
 // The same record read in a market that asks still counts from the decision.
 assert.equal(visit('required',[[key,'v1.'+store+'.11.'+(now-181*day)]]).state.marketing,false)
})

test('Global Privacy Control opts a visitor out of marketing where the market does not ask', () => {
 const read=readFileSync(new URL('./consent-read.js',import.meta.url),'utf8')
 const state=(cookie,w)=>vm.runInNewContext(read+';merqaConsentReader(window,document).get()',{window:{location:{protocol:'https:'},navigator:{},...w},
  document:{cookie,querySelector:()=>({content:'legacy',dataset:{store:'store'}})}})
 const stamp=Math.floor(Date.now()/1000)
 for(const signal of [{navigator:{globalPrivacyControl:true}},{__merqaGPC:true}]){
  assert.deepEqual({...state('',signal)},{mode:'legacy',decided:false,analytics:true,marketing:false})
  // A choice made on this store outranks the browser-wide signal in these markets.
  assert.equal(state('__Host-merqa_consent=v1.store.11.'+stamp,signal).marketing,true)
  assert.equal(state('merqa_tracking=granted',signal).marketing,true)
 }
 assert.equal(state('__Host-merqa_consent=v1.store.10.'+stamp,{}).marketing,false)
 // An unreadable choice allows nothing.
 assert.deepEqual({...state('__Host-merqa_consent=v1.other.11.'+stamp,{})},{mode:'legacy',decided:false,analytics:false,marketing:false})
 assert.equal(state('merqa_tracking=denied',{}).analytics,false)
})

test('a bootstrap response arriving after withdrawal erases newly delivered Meta cookies', async () => {
 const jar=new Map([['_fbp','stale'],['_fbc','stale']]), calls=[]
 const document={currentScript:{src:'https://shop.test/__merqa/consent.js?view=1'},querySelector:()=>({content:'required',dataset:{store:'store'}}),addEventListener(){},
  get cookie(){return [...jar].map(([key,value])=>key+'='+value).join('; ')},
  set cookie(line){if(line.includes('Max-Age=0;'))jar.delete(line.split('=')[0])}}
 const window={location:new URL('https://shop.test/'),navigator:{},fetch:async url=>{calls.push(url);return {ok:true}}}
 const script=['consent-read.js','consent.js'].map(name=>readFileSync(new URL(name,import.meta.url),'utf8')).join('\n')
 vm.runInNewContext(script,{window,document,URL})
 assert.equal(jar.size,0)
 assert.deepEqual(calls,['/__merqa/consent-withdraw'])
})

test("platform controls use the theme's words in every theme language", () => {
  const sources = name => readFileSync(new URL(name,import.meta.url),'utf8')
  for (const [lang,file] of [['en','en.default'],['de','de'],['fr','fr'],['es','es'],['ar','ar'],['ja','ja'],['nl','nl'],['pl','pl'],['it','it'],['pt','pt'],['sv','sv'],['da','da'],['nn','nb'],['no','nb'],['nb','nb'],['fi','fi'],['cs','cs']]) {
    const words = JSON.parse(readFileSync(new URL(`../../../../../../packages/go/starter/theme/locales/${file}.json`,import.meta.url),'utf8')).consent
    const events = new Map()
    const node = (tag) => ({ tag, dataset:{}, children:[], listeners:{}, style:{}, textContent:'',
      appendChild(n){ this.children.push(n) }, setAttribute(){}, addEventListener(type,fn){ this.listeners[type]=fn },
      querySelector(sel){ return this.children.find(n=>n.tag===sel) }, show(){this.open=true}, close(){this.open=false}, focus(){} })
    const host=node('div'),head=node('head')
    const document={head,documentElement:{lang,style:{setProperty(){}}},createElement:node,createTextNode:t=>({textContent:t}),
      querySelector:sel=>sel.startsWith('meta')?{content:'required',dataset:{store:'store',market:'de'}}:sel==='[data-merqa-consent-entry]'?null:host,
      addEventListener(type,fn){events.set(type,[...(events.get(type)||[]),fn])},
      dispatchEvent(e){for(const fn of events.get(e.type)||[]) fn(e)}, cookie:''}
    const ctx=vm.createContext({window:{location:new URL('https://shop.test/'),navigator:{},fetch:async()=>({ok:true})},document,URL,CustomEvent:class{constructor(type){this.type=type}}})
    // The reader ships ahead of the consent script on every page.
    vm.runInContext(sources('./consent-read.js')+'\n'+sources('./consent.js'),ctx)
    document.dispatchEvent({type:'DOMContentLoaded'})
    vm.runInContext(sources('./consent-controls.js'),ctx)
    const texts=[], walk=n=>{ if(n.textContent) texts.push(n.textContent); n.children?.forEach(walk) }
    walk(host)
    for (const key of ['settings','title','text','reject','accept','manage','analytics','analytics_text','marketing','marketing_text','save']) {
      assert.ok(texts.includes(words[key]), `${lang}: ${key} ${JSON.stringify(words[key])}`)
    }
    const [control,dialog]=host.children
    assert.equal(control.textContent,words.settings)
    assert.equal(dialog.open,true)
    const buttons=[];(function collect(n){ if(n.tag==='button') buttons.push(n); n.children?.forEach(collect) })(dialog)
    const reject=buttons.find(b=>b.textContent===words.reject), accept=buttons.find(b=>b.textContent===words.accept)
    assert.ok(reject && accept)
    assert.deepEqual(reject.style,accept.style,'accept and reject look the same')
  }
})

// A shopper-facing shell (checkout, pay, receipt, account) as the controls see it.
function shell({ lang = 'en', words, side, privacyUrl, wide = false, decided = false, entry = false } = {}) {
  const sources = name => readFileSync(new URL(name,import.meta.url),'utf8')
  const events = new Map()
  const node = (tag) => ({ tag, dataset:{}, children:[], listeners:{}, style:{}, textContent:'',
    appendChild(n){ this.children.push(n) }, setAttribute(){}, addEventListener(type,fn){ this.listeners[type]=fn },
    querySelector(sel){ return this.children.find(n=>n.tag===sel) }, show(){this.open=true}, close(){this.open=false}, focus(){} })
  const host=node('div'),head=node('head')
  if (words) host.dataset.words=typeof words==='string'?words:JSON.stringify(words)
  if (side) host.dataset.side=side
  if (privacyUrl) host.dataset.privacyUrl=privacyUrl
  const jar = new Map(decided ? [['merqa_consent','v1.store.00.1']] : [])
  const place = entry ? node('li') : null
  const document={head,documentElement:{lang,style:{setProperty(){}}},createElement:node,createTextNode:t=>({textContent:t}),
    querySelector:sel=>sel.startsWith('meta')?{content:'required',dataset:{store:'store',market:'de'}}:sel==='[data-merqa-consent-entry]'?place:host,
    addEventListener(type,fn){events.set(type,[...(events.get(type)||[]),fn])},
    dispatchEvent(e){for(const fn of events.get(e.type)||[]) fn(e)},
    get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
    set cookie(s){const [k,v]=s.split(';')[0].split('=');if(s.includes('Max-Age=0;'))jar.delete(k);else jar.set(k,v)}}
  const window={location:new URL('https://shop.test/'),navigator:{},fetch:async()=>({ok:true}),matchMedia:()=>({matches:wide}),innerHeight:720}
  const ctx=vm.createContext({window,document,URL,CustomEvent:class{constructor(type){this.type=type}}})
  vm.runInContext(sources('./consent-read.js')+'\n'+sources('./consent.js'),ctx)
  document.dispatchEvent({type:'DOMContentLoaded'})
  vm.runInContext(sources('./consent-controls.js'),ctx)
  const [control,dialog]=host.children
  const all=[];(function walk(n){ all.push(n); n.children?.forEach(walk) })(host)
  const byText=text=>all.find(n=>n.textContent===text)
  return { host, entry:place, control, dialog, all, byText, open:()=>document.dispatchEvent({type:'merqa:consent-open'}) }
}

// The checkout and account pages speak the theme's words (a merchant's edit included), with the built-in words only
// for what the theme does not say, and link the store's privacy policy (storefront-consent.md "Admin and theme handoff").
test('controls speak the theme words the shell passes', () => {
  const page = shell({ lang:'de', words:{ title:'Cookies bei Atelier', text:'Wir fragen zuerst.', settings:'Cookie-Einstellungen', accept:'' }, privacyUrl:'/datenschutz/' })
  assert.equal(page.control.textContent,'Cookie-Einstellungen','the page control')
  assert.ok(page.byText('Cookies bei Atelier') && page.byText('Wir fragen zuerst.'))
  assert.ok(page.byText('Alle akzeptieren'),'an empty theme word falls back to the built-in one')
  assert.ok(page.byText('Alle ablehnen'))
  assert.equal(page.byText('Datenschutzerklärung')?.href,'/datenschutz/','the privacy policy link')
  // Unreadable words never break the controls.
  const broken = shell({ lang:'en', words:'{' })
  assert.ok(broken.byText('Your privacy') && broken.control.textContent==='Privacy settings')
  // A first visit starts with the two answers; the choices stay out of sight until asked for, whatever the page's CSS.
  const details = page.all.find(n=>n.tag==='div' && n.children.some(c=>c.tag==='label'))
  assert.equal(details.style.display,'none')
  assert.equal(page.byText('Auswahl speichern').style.display,'none')
  page.byText('Auswahl anpassen').listeners.click()
  assert.equal(details.style.display,'grid')
  assert.equal(page.byText('Auswahl anpassen').style.display,'none')
  assert.equal(page.byText('Auswahl speichern').style.display,'')
})

// On wide screens the panel keeps off the page's primary column: the checkout family names the summary side.
test("wide controls keep off the page's primary area", () => {
  assert.equal(shell({ wide:true, side:'end' }).dialog.style.insetInline,'auto 16px','checkout, pay and receipt: over the summary')
  assert.equal(shell({ wide:true }).dialog.style.insetInline,'16px auto','other shells: the start corner')
  assert.equal(shell({ side:'end' }).dialog.style.insetInline,'12px','phones: full width, the page keeps room for it at its end')
  // Accept and reject stay the same control in the same look wherever the panel sits.
  const page = shell({ wide:true, side:'end' })
  assert.deepEqual(page.byText('Reject all').style, page.byText('Accept all').style)
})

// The checkout family gives the button a place of its own, at the end of the footer's policy links: the page styles it
// like them. The panel stays in its host, so a footer that moves with the page's views never closes or resets it.
test('the privacy button stands where the page places it, and the panel stays in its host', () => {
  const page = shell({ lang:'de', words:{ settings:'Cookie-Einstellungen' }, entry:true, decided:true })
  assert.deepEqual(page.entry.children.map(n=>[n.tag,n.type,n.textContent]),[['button','button','Cookie-Einstellungen']])
  const [control]=page.entry.children
  assert.deepEqual(control.style,{},'the page styles it')
  assert.equal(page.host.style.textAlign,undefined)
  assert.deepEqual(page.host.children.map(n=>n.tag),['dialog'],'only the panel is left in the host')
  const [dialog]=page.host.children, find=(n,text)=>n.textContent===text?n:n.children?.map(c=>find(c,text)).find(Boolean)
  dialog.close()
  control.listeners.click()
  assert.equal(dialog.open,true)
  let focused=false
  control.focus=()=>{focused=true}
  find(dialog,'Alle ablehnen').listeners.click()
  assert.equal(dialog.open,false)
  assert.ok(focused,'the focus goes back to the button in the footer')
  // Without a place (account, custom themes) the button keeps its own line and look.
  const own = shell({ decided:true })
  assert.deepEqual(own.host.children.map(n=>n.tag),['button','dialog'])
  assert.equal(own.control.style.fontSize,'13px')
})

test('blocked cookies do not trigger an endless series of consent requests', async () => {
  let keeps=0
  const document={
    querySelector:()=>({content:'required',dataset:{store:'store',market:'de'}}),
    get cookie(){return ''},set cookie(_) {},
    addEventListener(){},dispatchEvent(){}
  }
  const window={location:new URL('https://shop.test/'),navigator:{},fetch:async url=>{
    if(url.startsWith('/__merqa/consent-keep') && ++keeps>2) throw Error('stop runaway retries')
    return {ok:true}
  }}
  const source=['consent-read.js','consent.js'].map(n=>readFileSync(new URL(n,import.meta.url),'utf8')).join('\n')
  vm.runInNewContext(source,{window,document,URL,CustomEvent:class{}})
  for(const expected of [1,2]){
    window.MerqaConsent.set({analytics:false,marketing:false})
    await new Promise(resolve=>setImmediate(resolve))
    assert.equal(keeps,expected)
    assert.equal(window.MerqaConsent.get().marketing,false)
  }
})
