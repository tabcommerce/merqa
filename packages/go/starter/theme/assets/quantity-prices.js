// Quantity price tiers for the selected variant (catalog-pricing.md). Labels
// come from the server-rendered container; the table follows variant changes.
window.MerqaQuantityPrices = (product, variant, format, scale) => {
  let root = product.querySelector('[data-quantity-prices]');
  const tiers = variant?.quantity_prices || [];
  if (!root && tiers.length) {
    root = document.createElement('div'); root.dataset.quantityPrices = ''; root.className = 'stack';
    product.querySelector('[data-add-to-cart]')?.before(root);
  }
  if (!root) return;
  root.replaceChildren(); root.hidden = !tiers.length;
  if (!tiers.length) return;
  const labels = root.dataset || {};
  const title = document.createElement('strong'); title.className = 't-small'; title.textContent = labels.labelTitle || 'Quantity prices'; root.append(title);
  const table = document.createElement('table'); table.className = 't-small';
  for (const tier of tiers) {
    const row = document.createElement('tr'), quantity = document.createElement('th'), price = document.createElement('td');
    quantity.scope = 'row'; quantity.textContent = `${tier.minimum_quantity}+`;
    price.textContent = format(tier.price / scale);
    if (tier.unit_price) price.textContent += ` · ${format(tier.unit_price.amount / scale)} / ${tier.unit_price.reference}`;
    row.append(quantity, price); table.append(row);
  }
  root.append(table);
  const note = document.createElement('p'); note.className = 't-small t-muted'; note.textContent = labels.labelNote || 'Unit prices based on the total quantity of this variant in your cart. Final totals are calculated at checkout.'; root.append(note);
};
