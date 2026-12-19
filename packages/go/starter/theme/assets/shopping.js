// Base shopping overlays. Native dialogs supply focus containment and Escape.
(() => {
  const openers=new WeakMap(), openedAt=new WeakMap();
  const dialogs=[...document.querySelectorAll('[data-shopping-dialog]')];
  // The on-screen keyboard covers the page without resizing it: an open sheet sits above it (theme.css).
  const view=window.visualViewport;
  let covered=0;
  const keyboard=()=>{
    const gap=view && view.scale<1.02 && dialogs.some(dialog=>dialog.open)?Math.round(window.innerHeight-view.height-view.offsetTop):0, next=gap>80?gap:0;
    if(next===covered)return;
    covered=next;document.documentElement.style.setProperty('--merqa-keyboard',`${next}px`);
    if(next)document.activeElement?.scrollIntoView({block:'nearest'});
  };
  view?.addEventListener('resize',keyboard);view?.addEventListener('scroll',keyboard);
  const sync=()=>{document.documentElement.classList.toggle('shopping-open',dialogs.some(dialog=>dialog.open));keyboard();};
  // The page stays where it was: locking and unlocking its scroll can move it (scroll anchoring).
  let place=null;
  const restore=()=>{if(place!==null && Math.abs(window.scrollY-place)>1)window.scrollTo({top:place,behavior:'instant'});};
  window.MerqaDialogs={
    opener:dialog=>openers.get(dialog),
    open(dialog,opener){
      if(!dialogs.some(other=>other.open))place=window.scrollY;
      dialogs.filter(other=>other!==dialog&&other.open).forEach(other=>other.close());
      if(!dialog.open){openers.set(dialog,opener || document.activeElement);dialog.showModal();openedAt.set(dialog,performance.now());}
      sync();
    },
    close(dialog){dialog.close();},
  };
  // Theme editor: the cart drawer is open while its section is selected (editor events).
  if(window.__MERQA_PREVIEW__ && window.parent!==window){
    const drawerIn=event=>event.target instanceof Element ? event.target.querySelector('[data-cart-drawer]') : null;
    document.addEventListener('merqa:section:select',event=>{const drawer=drawerIn(event);if(drawer)window.MerqaDialogs.open(drawer);});
    document.addEventListener('merqa:section:deselect',event=>{const drawer=drawerIn(event);if(drawer?.open)drawer.close();});
  }
  dialogs.forEach(dialog=>{
    // The second click of a double click lands on the new backdrop: not a request to close.
    dialog.addEventListener('click',event=>{if((event.target===dialog && performance.now()-(openedAt.get(dialog)||0)>350) || event.target.closest('[data-dialog-close]'))dialog.close();});
    dialog.addEventListener('close',()=>{sync();if(!dialogs.some(other=>other.open)){const opener=openers.get(dialog);if(opener?.isConnected)opener.focus({preventScroll:true});restore();requestAnimationFrame(()=>{if(!dialogs.some(other=>other.open)){restore();place=null;}});}});
  });
})();
