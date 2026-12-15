// Price disclosures in the theme's translations, on every surface.
window.MerqaPriceNotice = function (node, notice) {
  node.replaceChildren();
  if (!notice) return;
  const labels = document.querySelector('[data-price-notice-labels]').dataset;
  node.append(document.createTextNode(labels[notice.tax]+' · '));
  const shipping = notice.shipping_text || labels[notice.shipping];
  if (notice.shipping_url && (/^\/(?![\/\\])/.test(notice.shipping_url) || /^https?:\/\//i.test(notice.shipping_url))) {
    const link = document.createElement('a');
    link.href = notice.shipping_url;
    link.textContent = shipping;
    node.append(link);
  } else node.append(document.createTextNode(shipping));
};

window.MerqaDeliveryTime = function (node, delivery) {
  const labels = document.querySelector('[data-price-notice-labels]').dataset;
  node.textContent = !delivery ? '' : delivery.varies ? labels.varies : labels.delivery+' '+delivery.text;
};

// A variant's price lines (snippets/price.liquid): the block keeps its drawn height, empty lines fold.
window.MerqaPriceLines = function (box, v, money) {
  if (!box.hasAttribute('data-fold')) { box.style.minHeight = box.getBoundingClientRect().height+'px'; box.setAttribute('data-fold', ''); }
  const line = (selector, value, fill) => box.querySelectorAll(selector).forEach(node => { if (!node.toggleAttribute('data-empty', value == null)) fill(node); });
  line('[data-unit-price]', v.unit_price, node => { node.textContent = money(v.unit_price.amount)+' / '+v.unit_price.reference; });
  line('[data-prior-price]', Number.isInteger(v.lowest_prior_price) ? 1 : null, node => { node.querySelector('[data-prior-amount]').textContent = money(v.lowest_prior_price); });
  line('[data-tax-shipping-notice]', v.tax_shipping_notice, node => window.MerqaPriceNotice(node, v.tax_shipping_notice));
  line('[data-delivery-time]', v.delivery_time, node => window.MerqaDeliveryTime(node, v.delivery_time));
};
