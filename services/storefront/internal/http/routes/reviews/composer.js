const $ = s => document.querySelector(s);
const params = new URLSearchParams(location.search), fragment = new URLSearchParams(location.hash.slice(1));
const token = fragment.get('token') || '';
// Keep the credential in this page's memory and fragment only; never put it in query strings or storage.
// ?order= carries the order number the account page shows, never Woo's internal order id.
const orderNumber = params.get('order') || '', productID = Number(params.get('product') || 0);
let choices = [], selected, attachments = [], busy = false, saveKey = crypto.randomUUID();
const notice = (text, error = false) => { $('#notice').textContent = text; $('#notice').classList.toggle('error', error); };
async function call(action, body) {
 const r = await fetch('/api/storefront/v1/reviews' + action + '?locale=' + encodeURIComponent(document.documentElement.lang), { method:'POST', credentials:'same-origin', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body) });
 const json = await r.json();
 // A password-protected store: enter the password first. The token stays out of the address (never a query string),
 // so the email link is opened again afterwards.
 if (r.status===401 && json.error==='password_required') { location.assign('/password?return_to='+encodeURIComponent(location.pathname)); const e=new Error('Enter the store password to continue.'); e.status=401; e.password=true; throw e; }
 if (!r.ok) { const e = new Error(json.error?.message || json.detail || 'Could not complete this request. Try again.'); e.status=r.status; throw e; } return json.data;
}
function identity() { return { token, order_number:selected?.order_number || orderNumber, product_id:selected?.item.product_id || productID }; }
function lock(value) { busy=value; $('#product').disabled=value; $('#review-form').querySelectorAll('input,textarea,button').forEach(el=>el.disabled=value); }
function revoke() { attachments.forEach(a=>{if(a.preview?.startsWith('blob:'))URL.revokeObjectURL(a.preview)}); }
function renderMedia() {
 $('#media').replaceChildren(); attachments.forEach((a,index)=>{const li=document.createElement('li'),name=document.createElement('span');name.textContent=a.name;li.append(name);
  if(a.preview || a.url){const el=document.createElement(a.mime_type.startsWith('video/')?'video':'img');el.src=a.preview||a.url;if(el.tagName==='VIDEO')el.controls=true;else el.alt=a.name;li.prepend(el);}
  const remove=document.createElement('button');remove.type='button';remove.textContent='Remove';remove.disabled=busy;remove.onclick=()=>{if(a.preview?.startsWith('blob:'))URL.revokeObjectURL(a.preview);attachments.splice(index,1);saveKey=crypto.randomUUID();renderMedia()};li.append(remove);$('#media').append(li);
 });
}
async function select() {
 revoke();selected=choices[Number($('#product').value)];const r=selected.item.review;
 $('#review-form').reset();lock(false);attachments=(r?.media||[]).map(a=>({...a}));saveKey=crypto.randomUUID();
 if(r){$('#review-form').elements.text.value=r.text;const radio=$(`#review-form input[value="${r.rating}"]`);if(radio)radio.checked=true;notice('Your review is '+(r.status==='approved'?'published':'awaiting moderation')+'. You can edit it below.');}else notice('Share your honest experience.');
 if(r && ['spam','trash'].includes(r.status)){notice('This review was removed by the merchant and cannot be edited.',true);lock(true);$('#product').disabled=false;}
 renderMedia();const current=selected;
 for(const a of attachments){if(a.url)continue;try{const data=await call('/media',{...identity(),id:a.id});if(current!==selected)return;a.preview=URL.createObjectURL(new Blob([Uint8Array.from(atob(data.bytes),c=>c.charCodeAt(0))],{type:data.mime_type}));renderMedia();}catch{notice('An existing attachment could not be previewed. You can still remove it.',true)}}
}
async function load() {
 try{const data=await call('/context',{token,order_number:orderNumber,product_id:productID});choices=data.orders.flatMap(o=>o.items.map(item=>({order_number:o.order_number,item})));if(!choices.length){notice('No completed purchases are available to review.');return}
  $('#identity').hidden=true;$('#compose').hidden=false;$('#product').replaceChildren(...choices.map((x,i)=>{const o=document.createElement('option');o.value=i;o.textContent=`${x.item.name} · Order #${x.order_number}`;return o}));await select();
 }catch(e){
  if(e.password){notice('Enter the store password to continue.');return;}
  if(e.status===401 && !token){notice('');}
  else if(e.status===401){notice('Your review link has expired or is invalid. Request a new link below.',true);}
  else{notice(e.message,true);}
  $('#identity').hidden=false;
 }
}
$('#product').onchange=select;
$('#review-form').oninput=()=>{saveKey=crypto.randomUUID()};
function base64(file){return new Promise((resolve,reject)=>{const r=new FileReader();r.onerror=()=>reject(new Error('Could not read file'));r.onload=()=>resolve(String(r.result).split(',')[1]);r.readAsDataURL(file)})}
$('#files').onchange=async e=>{
 const files=[...e.target.files];lock(true);try{
  for(const file of files){const video=file.type.startsWith('video/');if(!['image/jpeg','image/png','image/webp','video/mp4','video/webm'].includes(file.type)||file.size>(video?20:5)*1024*1024)throw new Error('Choose a supported photo or video within the size limit.');
   if(attachments.filter(a=>a.mime_type.startsWith(video?'video/':'image/')).length>=(video?1:5))throw new Error('Use at most five photos and one video.');
   notice(`Uploading ${file.name}…`);const media=await call('/upload',{...identity(),name:file.name,mime_type:file.type,bytes:await base64(file),idempotency_key:crypto.randomUUID()});media.preview=URL.createObjectURL(file);attachments.push(media);saveKey=crypto.randomUUID();renderMedia();
  }notice('Uploads ready. Submit your review to attach them.');
 }catch(e){notice(e.message,true)}finally{lock(false);$('#files').value='';renderMedia()}
};
$('#review-form').onsubmit=async e=>{e.preventDefault();if(busy)return;const data=new FormData(e.target);lock(true);try{const review=await call('/submit',{...identity(),rating:Number(data.get('rating')),text:data.get('text'),media_ids:attachments.map(a=>a.id),expected_version:selected.item.review?.version||'',idempotency_key:saveKey});selected.item.review=review;saveKey=crypto.randomUUID();notice(review.status==='approved'?'Thank you. Your review is published.':'Thank you. Your review has been submitted for approval.');}catch(e){notice(e.message+(e.status===409?' Reload this page before editing again.':''),true)}finally{lock(false)}};
$('#link-form').onsubmit=async e=>{e.preventDefault();const button=e.target.querySelector('button');button.disabled=true;try{const form=new FormData(e.target);const data=await call('/request-link',{order_number:String(form.get('order')||'').trim(),email:form.get('email')});notice(data.message)}catch(e){notice(e.message,true)}finally{button.disabled=false}};
window.addEventListener('pagehide',revoke);
// An email's unsubscribe link carries its purchase token in the fragment, never in the query string.
const unsubscribe=fragment.get('unsubscribe')||'';
// It asks first: a link scanner that opens the page changes nothing (product-reviews.md "Unsubscribe").
if(unsubscribe){
 history.replaceState(null,'',location.pathname);notice('Stop review emails from this store?');
 const box=$('#unsubscribe'),button=box.querySelector('button');box.hidden=false;
 button.onclick=()=>{button.disabled=true;return call('/unsubscribe',{token:unsubscribe}).then(d=>{box.hidden=true;notice(d.message)},e=>{button.disabled=false;notice(e.status===401?'This unsubscribe link is not valid.':e.message,true)});};
}
else load();
