import {test} from 'node:test'
import assert from 'node:assert/strict'
import {createRequire} from 'node:module'
const require=createRequire(import.meta.url)
const {safeReadForm}=require('./preview.js')
test('local preview form guard preserves same-origin searches and blocks transactions',()=>{
 assert.equal(safeReadForm('get','/search/?q=shirt','http://127.0.0.1:9292'),true)
 assert.equal(safeReadForm('GET','/fr/search/','http://127.0.0.1:9292'),true)
 assert.equal(safeReadForm('post','/checkout','http://127.0.0.1:9292'),false)
 assert.equal(safeReadForm('get','https://merchant.test/search/','http://127.0.0.1:9292'),false)
 assert.equal(safeReadForm('get','javascript:alert(1)','http://127.0.0.1:9292'),false)
 assert.equal(safeReadForm('get','//evil.test/','http://127.0.0.1:9292'),false)
})

const {cssUpdates}=require('./preview.js')
test('CSS hot updates require an adjacent snapshot and every changed stylesheet',()=>{
 const old='a'.repeat(64),next='b'.repeat(64),origin='http://127.0.0.1:9292'
 const href=`${origin}/__merqa/assets/${old}/theme.css`
 const state={version:next,css:{base:old,paths:['assets/theme.css']}}
 assert.deepEqual(cssUpdates(state,old,[href],origin),[{index:0,href:`${origin}/__merqa/assets/${next}/theme.css`}])
 assert.equal(cssUpdates(state,'c'.repeat(64),[href],origin),null)
 assert.equal(cssUpdates(state,old,[],origin),null)
 assert.equal(cssUpdates(state,old,[href],origin,[`/__merqa/assets/${old}/lazy.png`]),null)
 assert.equal(cssUpdates(state,old,[href.replace(origin,'https://elsewhere.test')],origin),null)
 assert.equal(cssUpdates({...state,css:{base:old,paths:['assets/a.js']}},old,[href],origin),null)
})

test('CSS updates advance unchanged styles too so retired snapshots are not requested on resize',()=>{
 const old='a'.repeat(64),next='b'.repeat(64),origin='http://127.0.0.1:9292'
 const state={version:next,css:{base:old,paths:['assets/local.css']}}
 const hrefs=['base.css','shopping.css','local.css'].map(name=>`${origin}/__merqa/assets/${old}/${name}`)
 assert.deepEqual(cssUpdates(state,old,hrefs,origin),hrefs.map((href,index)=>({index,href:href.replace(old,next)})))
 hrefs[0]=hrefs[0].replace(old,'c'.repeat(64))
 assert.equal(cssUpdates(state,old,hrefs,origin),null)
})

test('scenario picker follows private routes and keeps cart drawer fixtures available on public pages',()=>{
 const {scenariosFor}=require('./preview.js');
 assert.deepEqual(scenariosFor('/fr/account'),['','signed-in','error','success']);
 assert.deepEqual(scenariosFor('/checkouts/thank-you'),['','verify-email','login-required','error']);
 assert.deepEqual(scenariosFor('/checkouts/pay'),['','filled','empty','error','success']);
 for(const path of ['/pages/checkout','/blogs/news/account','/fr/pages/account'])assert.deepEqual(scenariosFor(path),['','empty','filled','error']);
 assert.deepEqual(scenariosFor('/fr/products/shirt'),['','empty','filled','error']);
});
