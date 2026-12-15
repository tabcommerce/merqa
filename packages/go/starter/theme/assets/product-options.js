// Definitions come from the product authority; the cart API validates them again.
window.MerqaCustomization = {
  render(product, fields) {
    product.querySelectorAll('[data-customization-inputs]').forEach(node => node.remove());
    if (!Array.isArray(fields) || !fields.length) return;
    const button = product.querySelector('[data-add-to-cart]');
    if (!button) return;
    const root = document.createElement('div'); root.dataset.customizationInputs = ''; root.className = 'stack';
    for (const field of fields) {
      const label = document.createElement('label'); label.className = field.type === 'checkbox' ? 'check' : 'field';
      const title = document.createElement('span'); title.className = field.type === 'checkbox' ? '' : 'label'; title.textContent = field.label + (field.required ? ' *' : '');
      const input = document.createElement(field.type === 'textarea' ? 'textarea' : 'input');
      if (field.type !== 'textarea') input.type = field.type === 'checkbox' ? 'checkbox' : 'text';
      input.className = field.type === 'checkbox' ? '' : field.type === 'textarea' ? 'textarea' : 'input';
      input.dataset.customizationKey = field.key; input.required = field.required;
      if (field.type !== 'checkbox') input.maxLength = field.max_length;
      if (field.type === 'checkbox') label.append(input, title); else label.append(title, input);
      root.append(label);
    }
    // Fields go above the quantity and button row when the theme marks that place.
    (product.querySelector('[data-customization-anchor]') || button).before(root);
  },
  read(product) {
    const values = {};
    for (const input of product.querySelectorAll('[data-customization-key]')) {
      if (!input.checkValidity()) { input.reportValidity(); return null; }
      if (input.type === 'checkbox') { if (input.checked) values[input.dataset.customizationKey] = 'true'; }
      else if (input.value.trim()) values[input.dataset.customizationKey] = input.value.trim();
    }
    return values;
  },
};
