// Animations › Product card to product page transition (loaded by ui.js only when page transitions and
// this transition are on): the clicked card's image and the product page's first image share a
// view-transition name, so the browser morphs one into the other.
const clear = () => document.querySelectorAll('[data-product-transition-media]').forEach((img) => { img.style.viewTransitionName = ''; img.removeAttribute('data-product-transition-media'); });
document.addEventListener('click', (event) => {
  const link = event.target.closest?.('.pcard a[href]');
  if (!link || event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
  const img = link.closest('.pcard')?.querySelector('.pcard-media img');
  clear();
  if (img) { img.style.viewTransitionName = 'merqa-product-media'; img.setAttribute('data-product-transition-media', ''); }
});
window.addEventListener('pageshow', clear);
