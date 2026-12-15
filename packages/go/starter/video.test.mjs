import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import {readFileSync} from 'node:fs'

test('Base leaves external video inert until marketing is granted and removes it on withdrawal', () => {
 const source=readFileSync(new URL('./theme/assets/video.js',import.meta.url),'utf8')
 const block=readFileSync(new URL('./theme/blocks/video.liquid',import.meta.url),'utf8')
 assert.match(block,/<template data-consent-media>\s*\{\{ block.settings.video \| external_video_tag[^]*?<\/template>/)
 const listeners={},players=[]
 const template={content:{firstElementChild:{cloneNode(){return {dataset:{},matches:()=>false,hasAttribute:()=>true,remove(){players.pop()}}}}},
   after:node=>players.push(node),get nextElementSibling(){return players[0]}}
 const document={addEventListener:(name,cb)=>listeners[name]=cb,querySelectorAll:s=>s.startsWith('template')?[template]:[]}
 let marketing=false
 const window={MerqaConsent:{get:()=>({mode:'required',marketing})}}
 vm.runInNewContext(source,{window,document})
 assert.equal(players.length,0)
 marketing=true;listeners['merqa:consent-change']();assert.equal(players.length,1)
 marketing=false;listeners['merqa:consent-change']();assert.equal(players.length,0)
})
