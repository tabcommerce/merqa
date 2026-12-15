import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { runInNewContext } from 'node:vm';

test('subscription links require explicit action and handle another link in the same tab', async () => {
 const source=await readFile(new URL('./subscriptions.js',import.meta.url),'utf8');
 const location={hash:'#confirm='+'a'.repeat(64),pathname:'/subscriptions/'};
 const handlers={},button={hidden:true,disabled:false,addEventListener:(_,fn)=>{handlers.click=fn;}},status={textContent:''};
 const requests=[];let resolve;
 runInNewContext(source,{location,URLSearchParams,AbortSignal,history:{replaceState(){location.hash='';}},window:{addEventListener:(name,fn)=>{handlers[name]=fn;}},document:{documentElement:{lang:'fr-FR'},getElementById:id=>id==='action'?button:status},fetch:async(_,init)=>{requests.push(JSON.parse(init.body));return await new Promise(done=>{resolve=done;});}});
 assert.equal(requests.length,0);
 const pending=handlers.click();
 location.hash='#unsubscribe='+'b'.repeat(64);
 assert.equal(typeof handlers.hashchange,'function','same-tab links never update the confirmation action');
 handlers.hashchange();
 assert.equal(button.textContent,'Unsubscribe');assert.equal(location.hash,'');
 resolve({ok:true,json:async()=>({data:{state:'subscribed'}})});await pending;
 assert.equal(button.hidden,false,'old response overwrote the new confirmation screen');
 const next=handlers.click();
 assert.deepEqual(requests[1],{action:'unsubscribe',token:'b'.repeat(64)});
 resolve({ok:true,json:async()=>({data:{state:'unsubscribed'}})});await next;
 assert.equal(button.hidden,true);assert.equal(status.textContent,'You have been unsubscribed.');
});

// WEB-12: older Safari has no AbortSignal.timeout; the confirmation still posts.
test('subscription links work without AbortSignal.timeout', async () => {
 const source=await readFile(new URL('./subscriptions.js',import.meta.url),'utf8');
 const location={hash:'#confirm='+'a'.repeat(64),pathname:'/subscriptions/'};
 const handlers={},button={hidden:true,disabled:false,addEventListener:(_,fn)=>{handlers.click=fn;}},status={textContent:''};
 const requests=[];
 runInNewContext(source,{location,URLSearchParams,AbortSignal:{},AbortController,setTimeout,clearTimeout,history:{replaceState(){location.hash='';}},window:{addEventListener:(name,fn)=>{handlers[name]=fn;}},document:{documentElement:{lang:'fr-FR'},getElementById:id=>id==='action'?button:status},fetch:async(url,init)=>{requests.push({url,...init});return {ok:true,json:async()=>({data:{state:'subscribed'}})};}});
 await handlers.click();
 assert.equal(requests.length,1);
 assert.equal(requests[0].url,'/api/storefront/v1/forms/subscription?locale=fr-FR');
 assert.equal(requests[0].signal.aborted,false);
 assert.equal(status.textContent,'Your newsletter subscription is confirmed.');
});

// storefront-password.md: confirming on a protected store answers 401 password_required; the page sends the visitor
// to the password page, returning to the newsletter page without the token (never in a query string).
test('confirming on a protected store goes to its password page', async () => {
 const source=await readFile(new URL('./subscriptions.js',import.meta.url),'utf8');
 const token='a'.repeat(64);
 const assigned=[];
 const location={hash:'#confirm='+token,pathname:'/subscriptions/',assign:url=>assigned.push(url)};
 const handlers={},button={hidden:true,disabled:false,addEventListener:(_,fn)=>{handlers.click=fn;}},status={textContent:''};
 runInNewContext(source,{location,URLSearchParams,AbortSignal,encodeURIComponent,history:{replaceState(){location.hash='';}},window:{addEventListener:(name,fn)=>{handlers[name]=fn;}},document:{documentElement:{lang:'fr-FR'},getElementById:id=>id==='action'?button:status},fetch:async()=>({ok:false,status:401,json:async()=>({error:'password_required',message:'Enter the store password to continue.'})})});
 await handlers.click();
 assert.deepEqual(assigned,['/password?return_to=%2Fsubscriptions%2F']);
 assert.ok(!assigned[0].includes(token),'the token went into a query string');
 assert.notEqual(status.textContent,'Enter the store password to continue.');
});
