// Upgrade the existing product options contract without replacing installed theme assets.
document.addEventListener('DOMContentLoaded', () => {
  const options = window.MerqaCustomization;
  if (!options) return;
  const encoded = new WeakMap();
  function upgrade(product, fields) {
    if (!Array.isArray(fields)) return;
    for (const input of product.querySelectorAll('input[data-customization-key]')) {
      if (!fields.some(field => field.key === input.dataset.customizationKey && field.type === 'file')) continue;
      input.removeAttribute('maxlength');
      input.type = 'file';
      input.accept = '.pdf,.png,.jpg,.jpeg';
      const hint = document.createElement('small');
      hint.textContent = 'PDF, PNG, JPEG · 1 MiB';
      input.after(hint);
      input.addEventListener('change', () => {
        const file = input.files[0];
        encoded.delete(input);
        input.setCustomValidity('');
        if (!file) return;
        if (!file.size || file.size > 1048576 || !/^[^|/\\]+\.(pdf|png|jpe?g)$/i.test(file.name)) {
          input.setCustomValidity(hint.textContent);
          input.reportValidity();
          return;
        }
        const reader = new FileReader();
        input.setCustomValidity('Reading file…');
        reader.onloadend = () => {
          if (input.files[0] !== file) return;
          if (reader.error || !reader.result) {
            input.setCustomValidity('Choose the file again.');
            input.reportValidity();
            return;
          }
          encoded.set(input, 'upload:' + file.name + '|' + reader.result.split(',')[1]);
          input.setCustomValidity('');
        };
        reader.readAsDataURL(file);
      });
    }
  }
  const { render, read } = options;
  options.render = function(product, fields) {
    render.call(this, product, fields);
    upgrade(product, fields);
  };
  options.read = function(product) {
    const values = read.call(this, product);
    if (values) {
      for (const input of product.querySelectorAll('input[type=file][data-customization-key]')) {
        if (encoded.has(input)) values[input.dataset.customizationKey] = encoded.get(input);
      }
    }
    return values;
  };
  for (const product of document.querySelectorAll('[data-product]')) {
    const root = product.closest('[data-product-root]') || product.parentElement;
    const json = root.querySelector('[data-product-json]');
    if (json) upgrade(product, JSON.parse(json.dataset.customizationFields || '[]'));
  }
});
