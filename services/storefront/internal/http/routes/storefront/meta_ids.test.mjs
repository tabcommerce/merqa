import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import {readFileSync} from 'node:fs'

test('first-party Meta identifiers follow consent',()=>{
 const js=readFileSync(new URL('./meta-ids.js',import.meta.url),'utf8')
 const jar=new Map(),writes=[]
 let enabled=true, preview=false
 const document={
  get currentScript(){return preview?null:{src:'https://shop.test/__merqa/analytics.js'+(enabled?'?meta=1':'')}},
  get cookie(){return [...jar].map(([k,v])=>k+'='+v).join('; ')},
  set cookie(line){writes.push(line); const [pair]=line.split(';'),[k,v]=pair.split('=');if(v)jar.set(k,v);else jar.delete(k)}
 }
 const window={location:new URL('https://shop.test/?fbclid=AbC'),crypto:{getRandomValues(a){a[0]=56;return a}}}
 function run(){vm.runInNewContext(js,{window,document,URL,Uint32Array})}
 run();assert.equal(writes.length,0)
 jar.set('merqa_tracking','granted');enabled=false;run();assert.equal(writes.length,0)
 preview=true;enabled=true;run();assert.equal(writes.length,0);preview=false
 window.MerqaAnalyticsConsent=false;run()
 assert.equal(jar.has('_fbp'),false);assert.equal(jar.get('merqa_tracking'),'denied')
 window.MerqaAnalyticsConsent=true;jar.set('merqa_tracking','granted');writes.length=0
 enabled=true;run();const first=jar.get('_fbp'),click=jar.get('_fbc')
 assert.match(first,/^fb\.1\.\d{13}\.\d+$/);assert.match(click,/^fb\.1\.\d{13}\.AbC$/)
 assert.ok(writes.every(w=>w.includes('Max-Age=7776000') && w.includes('Secure') && !w.includes('Domain')))
 run();window.location.search='';run();assert.equal(writes.length,2)
 window.location.search='?fbclid=New';run();assert.equal(jar.get('_fbp'),first);assert.match(jar.get('_fbc'),/\.New$/)
 jar.set('merqa_tracking','denied');window.MerqaMetaConsent(false);assert.equal(jar.has('_fbp')||jar.has('_fbc'),false)
})

test('the page loader reuses one private bootstrap across reloads, tabs and consent modes',()=>{
 const read=name=>readFileSync(new URL(name,import.meta.url),'utf8')
 for(const mode of ['required','legacy'])for(const bits of ['01','10','00']){
  const markup=[]
  const doc={currentScript:{dataset:{view:'view=1&market=de&item=51'}},cookie:'__Host-merqa_consent=v1.store.'+bits+'.'+Math.floor(Date.now()/1000),
   querySelector:()=>({content:mode,dataset:{store:'store'}}),write:s=>markup.push(s),addEventListener(){}}
  const w={location:new URL('https://shop.test/'),navigator:{}}
  const run=()=>vm.runInNewContext(read('./consent-read.js')+read('./analytics-loader.js')+'(function(){})',{document:doc,navigator:w.navigator,window:w,URLSearchParams})
  run();run()
  assert.equal(markup.length,2)
  assert.equal(markup[0],markup[1])
  assert.equal(markup[0].includes('view=1'),bits==='01')
  w.navigator.globalPrivacyControl=true;run()
  assert.equal(markup[2].includes('view=1'),mode==='legacy' && bits==='01')
 }
})
