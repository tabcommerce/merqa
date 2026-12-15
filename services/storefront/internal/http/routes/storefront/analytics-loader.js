// In enabled public HTML this parser-inserted runtime replaces the ordinary
// consent script. Its private child must run before subsequent theme scripts.
;(function(start) {
 const script=document.currentScript, view=script?.dataset?.view
 if (!view) { start(script); return }
 const observe=!navigator.webdriver && !document.prerendering && merqaConsentReader(window,document).get().marketing
 const query=observe ? '?'+new URLSearchParams(view).toString().replace(/&/g,'&amp;') : ''
 document.write('<script src="/__merqa/consent.js'+query+'"><\/script>')
 document.addEventListener('DOMContentLoaded',()=>start(script),{once:true})
})
