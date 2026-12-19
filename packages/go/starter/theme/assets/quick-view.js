// Quick view: the card's product in a dialog (packages/contracts/storefront-shopping.md). Loaded on demand by ui.js;
// shopping.js owns the dialog, theme.js the variant choice and cart.js the add.
(() => {
  const dialog=document.querySelector('[data-quick-view]');
  if(!dialog || window.MerqaQuickView)return;
  window.MerqaQuickView=true;
  const labels=document.querySelector('[data-shopping-labels]').dataset;
  const body=dialog.querySelector('[data-quick-content]');
  const loading=dialog.querySelector('[data-quick-loading]');
  const error=dialog.querySelector('[data-quick-error]');
  const detail=dialog.querySelector('[data-quick-detail]');
  const title=dialog.querySelector('[data-quick-title]');
  let selectedURL,hint;
  const skeletonMedia=dialog.querySelector('[data-quick-skeleton-media]');
  const el=(tag,text,cls)=>{const node=document.createElement(tag);if(text!==undefined)node.textContent=text;if(cls)node.className=cls;return node;};
  const safeURL=value=>{if(typeof value!=='string' || !value.trim())return null;try{const u=new URL(value,location.href);return ['https:','http:'].includes(u.protocol)?u:null;}catch{return null;}};
  const controller=window.MerqaShopping.latest({
    async load(url,signal){
      const response=await fetch(url,{credentials:'same-origin',cache:'no-store',signal:window.MerqaShopping.timeoutSignal(15000,signal)});
      if(!response.ok || new URL(response.url || url,location.href).origin!==location.origin)throw new Error('unavailable');
      const doc=new DOMParser().parseFromString(await response.text(),'text/html');
      const json=doc.querySelector('[data-quick-product-json]');if(!json)throw new Error('unavailable');
      const product=JSON.parse(json.textContent);
      if(!product || typeof product.title!=='string' || !Array.isArray(product.variants) || !product.variants.length || !Array.isArray(product.options))throw new Error('unavailable');
      return product;
    },
    change(state){
      if(state.status==='closed')return;
      loading.hidden=state.status!=='loading';error.hidden=state.status!=='error';body.hidden=state.status!=='content';
      if(state.status==='loading'){body.replaceChildren();title.textContent=hint?.title || labels.quickTitle;detail.href=state.key;
        // The card's own image stands in until the product arrives.
        if(skeletonMedia){const picture=safeURL(hint?.image);skeletonMedia.classList.toggle('skeleton',!picture);skeletonMedia.replaceChildren();if(picture){const img=el('img');img.src=picture.href;img.alt='';skeletonMedia.append(img);}}}
      if(state.status==='content')render(state.data);
    },
  });
  function render(product){
    title.textContent=product.title;
    const wrap=el('div',undefined,'quick');wrap.dataset.product='';wrap.dataset.quickProduct='true';
    const media=el('div',undefined,'media quick-media');const image=el('img');image.dataset.productImage='';image.alt=product.title;
    const initial=product.variants.find(v=>String(v.id)===String(product.selected_variant_id)) || product.variants.find(v=>v.available) || product.variants[0];
    // The picture follows the variant (theme.js sends merqa:variant). The one on show stays until the next has loaded;
    // a variant without its own takes the product's, and one that cannot load leaves what is there.
    const pictureOf=variant=>safeURL(variant?.image?.src || product.featured_image?.src)?.href || '';
    const standIn=safeURL(hint?.image);if(standIn){const under=el('img');under.src=standIn.href;under.alt='';under.addEventListener('error',()=>under.remove());media.append(under);}
    let wanted;
    const show=src=>{
      if(src===wanted)return;
      wanted=src;if(!src)return;
      const next=image.cloneNode();
      next.addEventListener('load',()=>{if(src===wanted)media.replaceChildren(next);},{once:true});
      next.addEventListener('error',()=>wrap.toggleAttribute('data-no-media',!media.childElementCount));
      next.src=src;
    };
    show(pictureOf(initial));
    // Without any picture there is no empty frame (theme.css).
    wrap.toggleAttribute('data-no-media',!wanted && !standIn);
    wrap.addEventListener('merqa:variant',event=>show(pictureOf(event.detail.variant)));
    const info=el('div',undefined,'product-info');
    const priceBox=el('div',undefined,'text-xl');priceBox.dataset.productPrice='';const priceStyle=el('span',undefined,'price');const price=el('span',undefined,'price-current');price.dataset.price='';const compare=el('s',undefined,'price-compare');compare.dataset.comparePrice='';priceStyle.append(compare,price);priceBox.append(priceStyle);info.append(priceBox);
    // Option values are names (older data) or objects with a name, a swatch and, for a combined listing, the sibling product's URL.
    const swatchNames=String(labels.swatchOptions||'').split(',').map(name=>name.trim()).filter(Boolean);
    product.options.forEach((option,index)=>{
      const field=el('fieldset',undefined,'options');const legend=el('legend',`${option.name}: `);const chosen=el('span',undefined,'t-muted font-normal');chosen.dataset.optionSelected='';legend.append(chosen);field.append(legend);
      const pills=el('div',undefined,'pills');field.append(pills);
      const visual=swatchNames.includes(String(option.source_name||'').trim().toLowerCase());
      option.values.forEach(raw=>{
        const value=typeof raw==='string'?raw:String(raw?.name ?? '');
        // The variant image, or the color the value names (snippets/variant-picker).
        const tone=visual&&product.tones?.[index]?.[value];
        const picture=visual&&(labels.variantImages!=='false'||raw?.product_url||!tone)?safeURL(raw?.swatch?.image?.src):null;
        const dot=picture||tone;
        const face=dot?el('span'):el('span',value);
        if(dot){face.style.setProperty(picture?'--swatch':'--swatch-color',picture?`url("${picture.href}")`:tone);face.append(el('span',value,'sr-only'));}
        const kind=dot?'pill pill-swatch':'pill';
        const unavailable=raw && typeof raw==='object' && raw.available===false;
        if(raw && typeof raw==='object' && raw.product_url){
          if(raw.selected){const current=el('span',undefined,kind);current.setAttribute('aria-current','true');current.title=value;if(unavailable)current.dataset.unavailable='';current.append(face);pills.append(current);chosen.textContent=value;return;}
          const sibling=safeURL(raw.product_url);if(!sibling || sibling.origin!==location.origin)return;
          const link=el('button',undefined,kind);link.type='button';link.title=value;if(unavailable)link.dataset.unavailable='';link.append(face);
          link.addEventListener('click',()=>{selectedURL=sibling.href;hint={title:'',image:''};controller.open(selectedURL);});pills.append(link);return;
        }
        const label=el('label',undefined,kind);label.title=value;const input=el('input');input.type='radio';input.name=`quick-option-${index}`;input.value=value;input.dataset.optionPosition=String(index+1);
        const first=typeof option.values[0]==='string'?option.values[0]:option.values[0]?.name;input.checked=initial.options[index]?initial.options[index]===value:first===value;
        if(input.checked)chosen.textContent=value;
        label.append(input,face);pills.append(label);
      });
      info.append(field);
    });
    // One row, kept in view at the sheet's end on phones: the quantity beside the button.
    const buy=el('div',undefined,'quick-buy');const row=el('div',undefined,'flex gap-2 buy-row');
    const stepper=dialog.querySelector('[data-quick-qty]')?.content.firstElementChild?.cloneNode(true);
    const quantity=stepper?stepper.querySelector('[data-quantity]'):el('input');
    if(!stepper){quantity.type='number';quantity.value='1';quantity.min='1';quantity.max='999';quantity.step='1';quantity.inputMode='numeric';quantity.dataset.quantity='';quantity.className='input';quantity.setAttribute('aria-label',labels.quantity);}
    const add=el('button',labels.add,'btn btn-lg btn-block');add.type='button';add.dataset.addToCart='';add.dataset.labelAvailable=labels.add;add.dataset.labelSoldOut=labels.soldOut;add.dataset.labelUnavailable=labels.unavailable;
    const message=el('p',undefined,'notice');message.dataset.tone='error';message.dataset.cartError='';message.setAttribute('role','alert');message.hidden=true;
    const retry=el('button',labels.reload,'btn btn-secondary btn-sm');retry.type='button';retry.dataset.cartReload='';retry.hidden=true;
    row.append(stepper || quantity,add);buy.append(message,retry,row);info.append(buy);wrap.append(media,info);
    const json=el('script');json.type='application/json';json.dataset.productJson='';json.dataset.customizationFields=JSON.stringify(product.customization_fields||[]);json.dataset.currency=product.currency;json.dataset.currencyDecimals=String(product.currency_decimals);json.textContent=JSON.stringify(product.variants);
    body.replaceChildren(wrap,json);window.MerqaProduct(wrap);
    const syncLink=()=>{const url=new URL(selectedURL,location.href);if(add.dataset.variantId)url.searchParams.set('variant',add.dataset.variantId);else url.searchParams.delete('variant');detail.href=url.href;
      if(window.MerqaCart?.synthetic){add.disabled=true;message.hidden=false;message.dataset.tone='info';message.setAttribute('role','status');message.textContent=labels.preview;}
      // Busy passes by itself (cart.js enables the button again); only an unknown result needs the shopper.
      if(window.MerqaCart?.state.busy)add.disabled=true;
      if(window.MerqaCart?.state.needsRead){add.disabled=true;message.dataset.tone='error';retry.hidden=false;message.hidden=false;message.textContent=labels.reconcile;}
    };
    wrap.addEventListener('change',syncLink);
    // One controller owns initial and subsequent selection, including zero-decimal money.
    wrap.dispatchEvent(new CustomEvent('change',{bubbles:false,detail:{initialize:true}}));
    syncLink();
  }
  dialog.addEventListener('close',()=>controller.close());
  dialog.querySelector('[data-quick-retry]').addEventListener('click',()=>controller.open(selectedURL));
  document.querySelectorAll('[data-quick-open]').forEach(button=>{button.hidden=false;});
  document.addEventListener('merqa:content',event=>(event.detail?.root||document).querySelectorAll('[data-quick-open]').forEach(button=>{button.hidden=false;}));
  document.addEventListener('click',event=>{
    const button=event.target.closest('[data-quick-open]');if(!button)return;
    const url=safeURL(button.dataset.productUrl);if(!url || url.origin!==location.origin)return;
    const card=button.closest('.pcard, [data-product-card], li');const cardImage=card?.querySelector('.pcard-media img, img');
    hint={title:card?.querySelector('.pcard-title')?.textContent.trim() || '',image:cardImage?.currentSrc || cardImage?.src || ''};
    event.preventDefault();selectedURL=url.href;window.MerqaDialogs.open(dialog,button);controller.open(selectedURL);
  });
})();
