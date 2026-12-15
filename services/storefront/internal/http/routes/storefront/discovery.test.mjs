import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import vm from 'node:vm'
const source = readFileSync(new URL('./analytics.js', import.meta.url), 'utf8')
function page({denied = false, webdriver = false} = {}) {
  const listeners = {}, calls = [], observers = []
  let cookie = denied ? 'merqa_tracking=denied' : ''
  const search = {dataset: {discoveryQuery: 'boots'}}
  const card = {dataset: {discoverySource: '1', discoveryTarget: '2', discoveryGroup: 'complementary'}}
  const doc = { readyState: 'complete', referrer: '', body: {dataset: {market: 'us', locale: 'en_US'}},
    getElementById: id => id === 'merqa-analytics' ? {textContent: '{"sessions":true}'} : null,
    get cookie() {return cookie}, set cookie(value) {if(value.startsWith('merqa_tracking=')) cookie = value.split(';')[0]},
    addEventListener: (name, fn) => (listeners[name] ||= []).push(fn),
    querySelectorAll: selector => selector === '[data-discovery-query]' ? [search] : selector === '[data-discovery-source]' ? [card] : [],
  }
  const w = {document:doc, URL, URLSearchParams, Date, navigator:{webdriver},
    location:{protocol:'https:',origin:'https://shop.test',hostname:'shop.test',pathname:'/search',search:'?q=boots',href:'https://shop.test/search?q=boots'},
    crypto:{randomUUID:()=> 'ec3c43e7-c2e8-4e9a-9b0c-fb3ad112d951'},
    fetch: async (url,init) => {calls.push({url,body:JSON.parse(init.body)});return {ok:true}},
    IntersectionObserver:class{constructor(fn){this.fn=fn;observers.push(this)}observe(){}unobserve(){}},
  }
  w.window=w;vm.runInNewContext(source,w)
  return {w,calls,search,card,observers,fire:(name,event)=>{for(const fn of listeners[name]||[])fn(event)}}
}
test('discovery observations stop when analytics consent is denied', () => {
  const p=page({denied:true});assert.equal(p.calls.length,0)
  p.w.MerqaAnalytics.consent(true)
  assert.equal(p.calls.length,1);assert.equal(p.calls[0].body.kind,'search');assert.equal(p.calls[0].body.query,'boots')
  assert.equal(p.calls[0].url,'/api/storefront/v1/discovery/events?market=us&locale=en_US')
  p.fire('merqa:catalog:updated',{});assert.equal(p.calls.length,1)
  p.w.MerqaAnalytics.consent(false)
  p.search.dataset.discoveryQuery='shoes';p.fire('merqa:catalog:updated',{})
  for(const o of p.observers)o.fn([{target:p.card,isIntersecting:true,intersectionRatio:1}])
  p.fire('click',{target:{closest: selector=>selector==='[data-discovery-source]'?p.card:null}})
  assert.equal(p.calls.length,1)
  p.w.MerqaAnalytics.consent(true);assert.equal(p.calls.length,2)
  for(const o of p.observers)o.fn([{target:p.card,isIntersecting:true,intersectionRatio:1}])
  assert.equal(p.calls.filter(c=>c.body.kind==='recommendation_impression').length,1)
  const count = p.calls.length
  p.fire('click',{target:{closest:selector=>selector==='[data-discovery-source]'?p.card:null}})
  assert.equal(p.calls.length,count) // Product-card buttons are not recommendation link clicks.
  p.fire('click',{target:{closest:selector=>selector==='[data-discovery-source]'?p.card:selector==='a[href]'?{getAttribute: name => name === 'href' ? '/products/boots/' : null}:null}})
  assert.equal(p.calls.at(-1).body.kind,'recommendation_click')
  assert.equal(p.calls.at(-1).body.target_id,2)
  const bot=page({webdriver:true});bot.fire('merqa:catalog:updated',{});assert.equal(bot.calls.length,0)
})
