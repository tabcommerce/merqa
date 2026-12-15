// Per-document coordination only. Woo owns the cart; never replay a write.
window.MerqaShopping = {
  cart({request, preview = false, scenario = 'empty', change = () => {}}) {
    const state = {busy: false, needsRead: false, data: null, error: null};
    const run = async (path, method, body) => {
      if (preview || state.busy || (method !== 'GET' && state.needsRead)) return false;
      state.busy = true; state.error = null; change(state);
      try {
        state.data = await request(path, method, body);
        state.needsRead = false;
        return true;
      } catch (error) {
        state.error = error;
        // A refused write (the server answered 4xx) changed nothing; only an
        // unknown outcome (network, timeout, 5xx) needs a read first.
        if (method !== 'GET' && !error?.rejected) state.needsRead = true;
        return false;
      } finally { state.busy = false; change(state); }
    };
    return {state, read: () => {
      if (!preview) return run('cart', 'GET');
      // Per-document synthetic data only. Never accepts customer/cart input or persists it.
      const filled = scenario === 'filled' || scenario === 'error';
      state.data = {items: filled ? [{key:'sample',title:'Sample shirt',quantity:2,total:5000,image:''}] : [], discounts:[],currency:'USD',currency_decimals:2,subtotal:filled?5000:0,discount_total:0,shipping_total:0,tax_total:0,total:filled?5000:0,problems:[]};
      state.error = scenario === 'error' ? new Error('Synthetic cart error. No cart was contacted.') : null;
      change(state);
      return Promise.resolve(true);
    }, write: run};
  },
  // Cart line quantities: each line's latest wanted quantity is written after a pause, one write at a time
  // while the cart is idle; settled() fires once nothing is unsent or in flight (storefront-shopping.md).
  quantities({cart, write, wait = 350, schedule = setTimeout, cancel = clearTimeout, settled = () => {}}) {
    const wanted = new Map(), timers = new Map(), ready = new Map();
    let inFlight = false;
    const q = {
      get settling() { return timers.size > 0 || ready.size > 0 || inFlight; },
      wanted: key => wanted.get(key),
      set(key, quantity, delay = wait) {
        cancel(timers.get(key)); ready.delete(key); wanted.set(key, quantity);
        timers.set(key, schedule(() => { timers.delete(key); ready.set(key, quantity); q.flush(); }, delay));
      },
      async flush() {
        if (inFlight || cart.state.busy) return;
        const next = ready.entries().next().value;
        if (!next) return;
        const [key, quantity] = next;
        ready.delete(key); inFlight = true;
        let ok = false;
        try { ok = await write(key, quantity); } finally { inFlight = false; }
        // Refused: the server's cart shows next; this line's later edits are dropped.
        if (!ok) { cancel(timers.get(key)); timers.delete(key); ready.delete(key); wanted.delete(key); }
        else if (!timers.has(key) && !ready.has(key)) wanted.delete(key);
        if (ready.size) q.flush(); else if (!q.settling) settled();
      },
    };
    return q;
  },
  latest({load, change}) {
    let revision = 0, controller;
    return {
      async open(key) {
        const current = ++revision;
        controller?.abort(); controller = new AbortController();
        change({status: 'loading', key});
        try {
          const data = await load(key, controller.signal);
          if (revision === current) change({status: 'content', key, data});
        } catch (error) {
          if (revision === current) change({status: 'error', key, error});
        }
      },
      close() { ++revision; controller?.abort(); change({status: 'closed'}); },
    };
  },
  // Another cart write (order note) on the single-flight lane.
  serial({cart, busy = () => false, pause = ms => new Promise(resolve => setTimeout(resolve, ms))}) {
    return async (path, method, body) => {
      while (cart.state.busy || busy()) await pause(50);
      return cart.write(path, method, body);
    };
  },
  // Timeout signal without AbortSignal.any/timeout (older Safari).
  timeoutSignal(ms, extra) {
    const controller = new AbortController();
    const fail = (name, message) => {
      try { return new DOMException(message, name); } catch { const error = new Error(message); error.name = name; return error; }
    };
    const timer = setTimeout(() => controller.abort(fail('TimeoutError', 'The request timed out.')), ms);
    const follow = () => { clearTimeout(timer); controller.abort(extra.reason ?? fail('AbortError', 'The request was aborted.')); };
    if (extra?.aborted) follow();
    else extra?.addEventListener('abort', follow, {once: true});
    return controller.signal;
  },
  // A cart line's option values the title does not already say. Woo names a variation "Product - Blue, M": only
  // whole values in that attribute part count, case-insensitively, so the S of "Sweater" never hides size S.
  variantText(title, options) {
    const text = String(title || ''), cut = text.lastIndexOf(' - ');
    const said = new Set(cut < 0 ? [] : text.slice(cut + 3).split(',').map(v => v.trim().toLowerCase()).filter(Boolean));
    return (Array.isArray(options) ? options : []).map(o => o && o.value).filter(v => v && !said.has(String(v).trim().toLowerCase())).join(' / ');
  },
  // Minor units in the store currency. Every price the theme prints goes through here or through Liquid's
  // money filter, and both use the shop's money_format (from the market language: "70,21 €" in German),
  // so a price a script redraws reads exactly as the server wrote it. Intl is only for another currency
  // or a page without the format.
  money(amount, currency, decimals = 2, lang = 'en') {
    const digits = Number.isInteger(decimals) && decimals >= 0 && decimals <= 4 ? decimals : 2;
    const shop = this.shopMoney();
    if (shop && shop.currency === currency && Number.isFinite(Number(amount))) return this.formatMoney(shop.format, Number(amount), digits);
    try {
      return new Intl.NumberFormat(lang || 'en', {style: 'currency', currency, minimumFractionDigits: digits, maximumFractionDigits: digits}).format(amount / 10 ** digits);
    } catch { return ''; }
  },
  /** The page's shop money format ({format, currency}) from #merqa-config, read once; null without one. */
  shopMoney() {
    if (this._shopMoney !== undefined) return this._shopMoney;
    let money = null;
    try {
      const config = JSON.parse(globalThis.document?.getElementById('merqa-config')?.textContent || '{}');
      if (typeof config.money?.format === 'string' && config.money.format.includes('{{') && config.money.currency) money = config.money;
    } catch { money = null; }
    return (this._shopMoney = money);
  },
  /** Liquid's money filter (engine/theme formatMoney): minor units through a Shopify-style format. */
  formatMoney(format, minor, decimals = 2) {
    return String(format).replace(/\{\{\s*(amount(?:_no_decimals)?(?:_with_(?:comma|apostrophe|space)_separator)?)\s*\}\}/g, (_, name) => {
      const digits = name.includes('_no_decimals') ? 0 : decimals;
      let thousands = ',', point = '.';
      if (name.endsWith('_with_comma_separator')) { thousands = '.'; point = ','; }
      else if (name.endsWith('_with_apostrophe_separator')) thousands = "'";
      else if (name.endsWith('_with_space_separator')) { thousands = ' '; point = ','; }
      // Halves round away from zero, as the server does.
      const value = Math.round(Math.abs(minor) / 10 ** (decimals - digits));
      const text = String(value).padStart(digits + 1, '0');
      const whole = digits ? text.slice(0, -digits) : text;
      const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, thousands);
      return (minor < 0 && value !== 0 ? '-' : '') + grouped + (digits ? point + text.slice(-digits) : '');
    });
  },
  /** The cart's problems as one sentence: those the theme words itself (by code, from the page's labels) in the
   * shopper's language, the rest as the store sent them. */
  problemText(problems, labels, locale) {
    const words = {gift_shortfall: labels?.giftShortfall};
    return (problems || []).map(p => {
      const text = words[p.code] || p.message;
      const v = p.params;
      return p.code === 'gift_shortfall' && v ? `${text} (${window.MerqaShopping.money(v.amount_minor, v.currency, v.currency_decimals, locale)})` : text;
    }).join(' ');
  },
};
