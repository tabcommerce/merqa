// Who the cart is for: a personal order or one of the buyer's company locations. cart.js loads this for a cart whose
// answer lists locations; the store prices the cart for the choice, and nothing about the buyer is kept here.
window.MerqaCompany = ({cart, save, root, element}) => {
  const company = {saving: null, draw};
  function draw() {
    const {data, error, needsRead} = cart.state;
    root()?.querySelectorAll('[data-cart-company]').forEach(box => {
      const rows = data?.company_locations || [], label = box.dataset;
      const select = box.querySelector('[data-company-select]'), terms = box.querySelector('[data-company-terms]'), refusal = box.querySelector('[data-company-error]');
      const chosen = rows.find(row => row.id === data.company_location_id);
      const options = [['', label.personal], ...rows.map(row => [row.id, `${row.company} · ${row.name}`])];
      box.hidden = !rows.length;
      if (!label.options) select.addEventListener('change', choose);
      // Replacing the options would close an open list.
      if (label.options !== JSON.stringify(options)) {
        label.options = JSON.stringify(options);
        select.replaceChildren(...options.map(([value, text]) => { const option = element('option', text); option.value = value; return option; }));
      }
      select.disabled = Boolean(company.saving) || needsRead;
      if (!company.saving) select.value = chosen?.id || '';
      terms.textContent = chosen ? [
        chosen.terms > 0 && label.terms.replace('%days%', chosen.terms),
        chosen.deposit_percent > 0 && label.deposit.replace('%percent%', new Intl.NumberFormat(document.documentElement.lang, {style: 'percent'}).format(chosen.deposit_percent / 100)),
        chosen.review && label.review,
      ].filter(Boolean).join(' · ') : '';
      terms.hidden = !terms.textContent;
      refusal.textContent = error?.rejected && error.path === 'checkout/customer' ? error.message : '';
      refusal.hidden = !refusal.textContent;
    });
  }
  function choose(event) {
    const select = event.currentTarget, held = document.activeElement === select, company_location_id = select.value;
    // Set before the write, which draws at once.
    company.saving = true; select.disabled = true;
    company.saving = save('checkout/customer', 'PUT', {company_location_id}).then(ok => {
      // Refused or unanswered: back to what the store last said.
      company.saving = null; draw();
      if (held && (!document.activeElement || document.activeElement === document.body)) select.focus({preventScroll: true});
      return ok;
    });
  }
  return company;
};
