import { afterEach, expect, test, vi } from 'vitest'
import { providers } from './providers'

afterEach(() => vi.unstubAllGlobals())

const memoryStorage = () => {
  const items = new Map<string, string>()
  return { getItem: (k: string) => items.get(k) ?? null, setItem: (k: string, v: string) => void items.set(k, v), removeItem: (k: string) => void items.delete(k) }
}

class Field {
  value = ''
  checked = false
  style: Record<string, string> = {}
  textContent = ''
  className = ''
  hidden = false
  children: Field[] = []
  change?: () => void
  focused = false
  attributes: Record<string, string> = {}
  constructor(readonly tag: string) {}
  get tagName() { return this.tag.toUpperCase() }
  contains(node: unknown): boolean { return node === this || this.children.some(child => child.contains(node)) }
  setAttribute(name: string, value: string) { this.attributes[name] = value }
  focus() { this.focused = true }
  append(...children: Field[]) { this.children.push(...children) }
  replaceChildren(...children: Field[]) { this.children = children }
  addEventListener(name: string, callback: () => void) {
    if (name === 'change') this.change = callback
  }
}

// Where the buyer is while a Stripe step runs: on this page itself, or in a window or frame Stripe opened (Link's modal is
// a frame that takes focus, Klarna's playground a popup window). `fields`: focus stays in the card input, a frame Stripe
// mounted inside checkout's payment fields (2026-11-28 probe: Link's modal frame is outside them, under the body).
type Page = { focused: boolean; frame: boolean; hidden: boolean; fields: boolean }

function setup(capabilities: Record<string, unknown> = { confirmation_tokens: true, regional_confirmation_tokens: true, klarna_confirmation_tokens: true }, { linkFails = false, submit = async (): Promise<object> => ({}) } = {}) {
  const failed = new Map<string, () => void>()
  // The input frames each mounted element put into the page, newest last.
  const frames: Field[] = []
  type Options = { currency: string; paymentMethodTypes?: string[]; allowedPaymentMethodTypes?: string[] }
  // The method the buyer picked inside the mounted element (Stripe's change event), e.g. link for the Bank tab.
  let picked = ''
  let pick: (type: string) => void = () => {}
  // The Payment Element options of each create(), e.g. wallets.link.
  const created: { wallets?: Record<string, string> }[] = []
  const elements = vi.fn((options: Options) => {
    let ready: () => void
    let loadError: () => void
    return {
      options,
      create: (_type: string, paymentOptions: { wallets?: Record<string, string> }) => (created.push(paymentOptions), {
        on(event: string, callback: (event?: unknown) => void) {
          if (event === 'ready') ready = callback
          if (event === 'loaderror') loadError = callback
          if (event === 'change') pick = type => { picked = type; callback({ value: { type } }) }
        },
        mount(container: Field) {
          const frame = new Field('iframe')
          container.append(frame)
          frames.push(frame)
          if (options.currency === 'eur' && options.paymentMethodTypes?.includes('klarna')) loadError()
          // An account where the card and wallet element cannot load with Link: checkout falls back to card only.
          else if (linkFails && options.paymentMethodTypes?.includes('link')) loadError()
          else if (options.allowedPaymentMethodTypes?.[0] === 'ideal' && failed.has('ideal')) failed.set('ideal', loadError)
          else ready()
        },
        destroy() {},
      }),
      update: vi.fn(),
      submit: () => submit(),
    }
  })
  const createPaymentMethod = vi.fn(async () => ({ paymentMethod: { id: 'pm_' + (picked || 'card'), type: picked || 'card' } }))
  const createConfirmationToken = vi.fn(async (input: { elements: { options: Options } }) => ({ confirmationToken: {
    id: 'ctoken_test',
    payment_method_preview: { type: input.elements.options.allowedPaymentMethodTypes?.[0] || picked || 'card' },
  } }))
  vi.stubGlobal('window', { Stripe: () => ({ elements, createPaymentMethod, createConfirmationToken }) })
  const nodes: Field[] = []
  const page: Page = { focused: true, frame: false, hidden: false, fields: false }
  vi.stubGlobal('document', { body: {}, createElement: (tag: string) => {
    const node = new Field(tag)
    nodes.push(node)
    return node
  },
  hasFocus: () => page.focused,
  get activeElement() { return page.frame ? new Field('iframe') : page.fields ? frames.at(-1) : { tagName: 'BUTTON' } },
  get visibilityState() { return page.hidden ? 'hidden' : 'visible' } })
  vi.stubGlobal('getComputedStyle', () => ({ getPropertyValue: () => '' }))

  const stripe = providers(key => key).stripe
  if (!stripe) throw new Error('Stripe provider was not registered')
  const root = new Field('div')
  const config = { publishable_key: 'pk_test_example', ...capabilities }
  const mount = (currency: string) => stripe.mount(root as unknown as HTMLElement, config, 2500, currency)
  const shown = (node: Field): Field[] => [node, ...node.children.flatMap(shown)]
  // The method list Stripe's provider draws: one radio per method, card and wallets first (value '').
  const radios = () => shown(root).filter(node => node.tag === 'input' && node.attributes.type === 'radio')
  const select = () => {
    if (!radios().length) throw new Error('The regional payment methods were not mounted')
    return (method: string) => {
      const radio = radios().find(node => node.attributes.value === method)
      if (!radio?.change) throw new Error('No radio for ' + method)
      for (const other of radios()) other.checked = other === radio
      radio.change()
    }
  }
  // The methods the list currently offers besides card and wallets, when it is on the page.
  const offered = () => radios().map(radio => radio.attributes.value).filter(Boolean)
  // The plain line under a method's name.
  const line = (method: string) => {
    const option = shown(root).find(node => node.tag === 'label' && node.children.some(child => child.attributes.value === method && child.attributes.type === 'radio'))
    return option ? shown(option).filter(node => node.className.includes('merqa-co-tile__detail')).map(node => node.textContent).join(' ') : ''
  }
  return { stripe, elements, created, createPaymentMethod, createConfirmationToken, failed, mount, select, root, offered, line, page, pick: (type: string) => pick(type) }
}

test('regional Stripe elements use only the selected bank method', async () => {
  const { stripe, elements, createPaymentMethod, mount, select } = setup()
  await mount('EUR')
  // Without Klarna in it, the card and wallet element loads in EUR too.
  expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card', 'link'] }))
  await expect(stripe.paymentData({ country: 'AT' })).resolves.toEqual({ merqa_payment_method: 'pm_card' })
  for (const method of ['ideal', 'sepa_debit']) {
    select()(method)
    await expect(stripe.paymentData({ country: 'AT' })).resolves.toEqual({
      merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: method,
    })
    expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ allowedPaymentMethodTypes: [method] }))
    expect(elements.mock.lastCall?.[0]).not.toHaveProperty('paymentMethodTypes')
  }
  await mount('USD')
  expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card', 'link'] }))
  await expect(stripe.paymentData({ country: 'US' })).resolves.toEqual({ merqa_payment_method: 'pm_card' })
  expect(createPaymentMethod).toHaveBeenCalledTimes(2)
})

test('an unavailable regional Stripe method immediately offers another selection', async () => {
  const { stripe, failed, mount, select, root } = setup()
  await mount('EUR')
  const choose = select()
  const messages = (node: Field): string[] => [node.textContent, ...node.children.flatMap(messages)]
  failed.set('ideal', () => {})
  choose('ideal')
  failed.get('ideal')?.()
  await vi.waitFor(() => expect(messages(root)).toContain('stripe_regional_unavailable'))

  choose('')
  await expect(stripe.paymentData({ country: 'AT' })).resolves.toEqual({ merqa_payment_method: 'pm_card' })
  expect(messages(root)).not.toContain('stripe_regional_unavailable')

  choose('ideal')
  choose('sepa_debit')
  failed.get('ideal')?.()
  await expect(stripe.paymentData({ country: 'AT' })).resolves.toMatchObject({ merqa_stripe_method_type: 'sepa_debit' })
  expect(messages(root)).not.toContain('stripe_regional_unavailable')
})

test('klarna uses its own single-method Stripe element in Klarna currencies', async () => {
  // In USD the selector offers Klarna only when the card and wallet element runs without Link (see the next test).
  const { stripe, elements, mount, select, offered } = setup(undefined, { linkFails: true })
  await mount('USD')
  expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card'] }))
  expect(offered()).toEqual(['klarna'])
  select()('klarna')
  await expect(stripe.paymentData({ country: 'US', email: 'buyer@example.com' })).resolves.toEqual({
    merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'klarna',
  })
  expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ allowedPaymentMethodTypes: ['klarna'], currency: 'usd' }))
  expect(elements.mock.lastCall?.[0]).not.toHaveProperty('paymentMethodTypes')

  await mount('EUR')
  expect(offered()).toEqual(['ideal', 'sepa_debit', 'klarna'])
  await mount('JPY')
  expect(offered()).toEqual([])
  for (const options of elements.mock.calls.map(call => call[0])) expect(options.paymentMethodTypes ?? []).not.toContain('klarna')

  const older = setup({ confirmation_tokens: true, regional_confirmation_tokens: true })
  await older.mount('USD')
  expect(older.offered()).toEqual([])
  await older.mount('EUR')
  expect(older.offered()).toEqual(['ideal', 'sepa_debit'])
})

test('link in the card and wallet element pays with a Stripe payment method that Woo confirms', async () => {
  // Stripe refuses manual confirmation of an Elements-issued ConfirmationToken, and Link cannot be the only method of an element.
  // Link (the Bank tab, a Link-saved card, Klarna through Link) is sent like a card instead.
  const { stripe, createPaymentMethod, createConfirmationToken, mount, pick } = setup()
  for (const currency of ['USD', 'EUR']) {
    await mount(currency)
    pick('link')
    await expect(stripe.paymentData({ country: 'US', email: 'buyer@example.com' })).resolves.toEqual({ merqa_payment_method: 'pm_link' })
    pick('card')
    await expect(stripe.paymentData({ country: 'US' })).resolves.toEqual({ merqa_payment_method: 'pm_card' })
  }
  expect(createConfirmationToken).not.toHaveBeenCalled()
  expect(createPaymentMethod).toHaveBeenCalledTimes(4)
})

test('in USD with Link on, Klarna is left to the tab Link adds to the card and wallet element', async () => {
  // Link adds its own Klarna tab to the element in USD whatever method list it gets, so the selector would show Klarna twice.
  const { stripe, elements, mount, offered, root } = setup()
  const selectorShown = () => {
    const shown = (node: Field): Field[] => [node, ...node.children.flatMap(shown)]
    return shown(root).some(node => node.attributes.role === 'radiogroup')
  }
  await mount('USD')
  expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card', 'link'], currency: 'usd' }))
  expect(offered()).toEqual([])
  expect(selectorShown()).toBe(false)
  await expect(stripe.paymentData({ country: 'US' })).resolves.toEqual({ merqa_payment_method: 'pm_card' })

  // The other twelve Klarna currencies keep Stripe's Klarna in the selector.
  for (const currency of ['AUD', 'CAD', 'CHF', 'CZK', 'DKK', 'GBP', 'NOK', 'NZD', 'PLN', 'RON', 'SEK']) {
    await mount(currency)
    expect(offered()).toEqual(['klarna'])
  }
  await mount('EUR')
  expect(offered()).toEqual(['ideal', 'sepa_debit', 'klarna'])

  // A currency change on the page follows the same rule.
  stripe.update(2500, 'USD')
  await vi.waitFor(() => expect(elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card', 'link'], currency: 'usd' })))
  expect(offered()).toEqual([])
  stripe.update(2500, 'GBP')
  await vi.waitFor(() => expect(offered()).toEqual(['klarna']))

  // Without Link in the element (fallback to card only, or no confirmation tokens), USD offers Stripe's Klarna: never no Klarna at all.
  const fallback = setup(undefined, { linkFails: true })
  await fallback.mount('USD')
  expect(fallback.elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card'] }))
  expect(fallback.offered()).toEqual(['klarna'])
  fallback.select()('klarna')
  await expect(fallback.stripe.paymentData({ country: 'US' })).resolves.toEqual({ merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'klarna' })
  fallback.stripe.update(2500, 'GBP')
  await vi.waitFor(() => expect(fallback.offered()).toEqual(['klarna']))
  fallback.stripe.update(2500, 'USD')
  await vi.waitFor(() => expect(fallback.elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card'], currency: 'usd' })))
  expect(fallback.offered()).toEqual(['klarna'])

  const noTokens = setup({ regional_confirmation_tokens: true, klarna_confirmation_tokens: true })
  await noTokens.mount('USD')
  expect(noTokens.offered()).toEqual(['klarna'])
})

test('a Stripe step that opens its own window waits for the buyer, and a stall on the page still releases the form', async () => {
  // Klarna through Link: elements.submit() opens Link's modal (consent, code, Klarna's popup, a card) and returns when
  // the buyer finishes, often well past 15 seconds. The 2026-11-28 browser run dropped the submission at 16 s.
  vi.useFakeTimers()
  try {
    let finish: (value: object) => void = () => {}
    const modal = setup(undefined, { submit: () => new Promise(resolve => { finish = resolve }) })
    await modal.mount('USD')
    modal.pick('link')
    const paid = modal.stripe.paymentData({ country: 'US', email: 'buyer@example.com' })
    let settled = false
    void paid.then(() => { settled = true }, () => { settled = true })
    modal.page.frame = true // in Link's modal
    await vi.advanceTimersByTimeAsync(20_000)
    modal.page.frame = false
    modal.page.focused = false // in Klarna's popup window
    await vi.advanceTimersByTimeAsync(40_000)
    modal.page.hidden = true // another tab
    await vi.advanceTimersByTimeAsync(20_000)
    modal.page.hidden = false
    modal.page.focused = true
    modal.page.frame = true // back in Link's modal: adds a card and confirms
    await vi.advanceTimersByTimeAsync(10_000)
    expect(settled).toBe(false)
    finish({})
    await expect(paid).resolves.toEqual({ merqa_payment_method: 'pm_link' })

    // Stripe never answers while the buyer looks at this page: the pay button is released after 15 seconds.
    const stalled = setup(undefined, { submit: () => new Promise(() => {}) })
    await stalled.mount('USD')
    const stuck = stalled.stripe.paymentData({ country: 'US' })
    const released = expect(stuck).rejects.toThrow('payment_unavailable')
    await vi.advanceTimersByTimeAsync(15_000)
    await released

    // The clock starts over when the buyer comes back from Stripe's window.
    const back = setup(undefined, { submit: () => new Promise(() => {}) })
    await back.mount('USD')
    back.page.frame = true
    const waiting = back.stripe.paymentData({ country: 'US' })
    let failed = false
    void waiting.catch(() => { failed = true })
    await vi.advanceTimersByTimeAsync(60_000)
    back.page.frame = false
    await vi.advanceTimersByTimeAsync(14_000)
    expect(failed).toBe(false)
    await vi.advanceTimersByTimeAsync(1_000)
    await expect(waiting).rejects.toThrow('payment_unavailable')
  } finally {
    vi.useRealTimers()
  }
})

test('a stall while the buyer stays in the card fields still releases the form, and the Link modal still waits', async () => {
  // Pressing Pay (or Enter) with the card number focused leaves focus in the Payment Element's own frame. That is the
  // buyer on this page, not a window Stripe opened: the 15 seconds count there, or a submission that never returns holds
  // the pay button forever (2026-11-28 closure review).
  vi.useFakeTimers()
  try {
    const card = setup(undefined, { submit: () => new Promise(() => {}) })
    await card.mount('USD')
    card.page.fields = true
    let released = ''
    void card.stripe.paymentData({ country: 'US' }).catch((error: Error) => { released = error.message })
    await vi.advanceTimersByTimeAsync(15_000)
    expect(released).toBe('payment_unavailable')

    // Link's modal is a frame outside the payment fields: the clock waits there as before, then counts again once
    // focus is back in the card input.
    const modal = setup(undefined, { submit: () => new Promise(() => {}) })
    await modal.mount('USD')
    modal.page.frame = true
    let failed = ''
    void modal.stripe.paymentData({ country: 'US' }).catch((error: Error) => { failed = error.message })
    await vi.advanceTimersByTimeAsync(60_000)
    expect(failed).toBe('')
    modal.page.frame = false
    modal.page.fields = true
    await vi.advanceTimersByTimeAsync(15_000)
    expect(failed).toBe('payment_unavailable')
  } finally {
    vi.useRealTimers()
  }
})

test('when the Stripe account has Link off, the card and wallet element runs without Link and USD offers Klarna in the selector', async () => {
  // Woo's manual intent follows the account's default payment method configuration: with Link off Stripe refuses a link
  // payment method, so Bridge says link: false and the element must not show Link's Bank and Klarna tabs.
  const off = setup({ confirmation_tokens: true, regional_confirmation_tokens: true, klarna_confirmation_tokens: true, link: false })
  await off.mount('USD')
  expect(off.elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card'], currency: 'usd' }))
  expect(off.created.at(-1)?.wallets).toEqual({ link: 'never', applePay: 'auto', googlePay: 'auto' })
  expect(off.offered()).toEqual(['klarna'])
  await expect(off.stripe.paymentData({ country: 'US' })).resolves.toEqual({ merqa_payment_method: 'pm_card' })
  off.select()('klarna')
  await expect(off.stripe.paymentData({ country: 'US' })).resolves.toEqual({ merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'klarna' })

  // On, or unknown (Bridge could not read the setting): Link as before, and USD leaves Klarna to Link's tab.
  for (const link of [true, undefined]) {
    const on = setup({ confirmation_tokens: true, regional_confirmation_tokens: true, klarna_confirmation_tokens: true, link })
    await on.mount('USD')
    expect(on.elements).toHaveBeenLastCalledWith(expect.objectContaining({ paymentMethodTypes: ['card', 'link'] }))
    expect(on.created.at(-1)?.wallets).toEqual({ applePay: 'auto', googlePay: 'auto' })
    expect(on.offered()).toEqual([])
  }
})

test('connect regional offers follow the shopper and preserve the generation', async () => {
  const { stripe, mount, select, offered, elements } = setup({ stripe_generation: '7', shopper_country: 'NL', connect_methods: { ideal: ['NL'] } })
  await mount('EUR')
  expect(offered()).toEqual(['ideal'])
  select()('ideal')
  await expect(stripe.paymentData({ country: 'NL' })).resolves.toEqual({
    merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'ideal', merqa_stripe_generation: '7',
  })
  stripe.update(2500, 'EUR', { country: 'BE', methods: { ideal: ['NL'] } })
  expect(offered()).toEqual([])
  stripe.update(2500, 'USD')
  expect(offered()).toEqual([])
  expect(elements.mock.lastCall?.[0].paymentMethodTypes).toEqual(['card'])
  const otherCountry = setup({ stripe_generation: '7', shopper_country: 'BE', connect_methods: { ideal: ['NL'] } })
  await otherCountry.mount('EUR')
  expect(otherCountry.offered()).toEqual([])
})

test('Belgian Connect shopper can pay with Bancontact', async () => {
  const { stripe, mount, select, offered } = setup({ stripe_generation: '2', shopper_country: 'BE', connect_methods: { ideal: ['NL'], bancontact: ['BE'] } })
  await mount('EUR')
  expect(offered()).toEqual(['bancontact'])
  select()('bancontact')
  await expect(stripe.paymentData({ country: 'BE' })).resolves.toEqual({
    merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'bancontact', merqa_stripe_generation: '2',
  })
})

test('SEPA checkout submits the connected account token for the hosted mandate', async () => {
  const { stripe, mount, select, offered, createConfirmationToken, created, line } = setup({ stripe_generation: '9', shopper_country: 'DE', connect_methods: { sepa_debit: ['DE'] } })
  await mount('EUR')
  // Before the shopper commits: one plain line on the debit, and Stripe's own mandate (it names the creditor) always shown.
  expect(line('sepa_debit')).toBe('sepa_debit_line')
  select()('sepa_debit')
  expect(created.at(-1)).toMatchObject({ terms: { sepaDebit: 'always' } })
  await expect(stripe.paymentData({ country: 'DE' })).resolves.toEqual({
    merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'sepa_debit', merqa_stripe_generation: '9',
  })
  expect(createConfirmationToken).toHaveBeenCalledTimes(1)
  stripe.update(1000001, 'EUR')
  expect(offered()).toEqual([])
})

test('regional methods are listed in country order with one plain line each', async () => {
  const dutch = setup({ stripe_generation: '3', shopper_country: 'NL', connect_methods: { sepa_debit: ['NL', 'BE', 'DE'], bancontact: ['BE'], ideal: ['NL'] } })
  await dutch.mount('EUR')
  expect(dutch.offered()).toEqual(['ideal', 'sepa_debit'])
  expect([dutch.line(''), dutch.line('ideal'), dutch.line('sepa_debit')]).toEqual(['', 'bank_redirect', 'sepa_debit_line'])
  const belgian = setup({ stripe_generation: '3', shopper_country: 'BE', connect_methods: { sepa_debit: ['NL', 'BE', 'DE'], bancontact: ['BE'], ideal: ['NL', 'BE'] } })
  await belgian.mount('EUR')
  // The shopper's own bank method leads, then the other bank redirect, then the debit.
  expect(belgian.offered()).toEqual(['bancontact', 'ideal', 'sepa_debit'])
  expect(belgian.line('bancontact')).toBe('bank_redirect')
  // Only card and wallets: no list at all, exactly as before.
  const german = setup({ stripe_generation: '3', shopper_country: 'DE', connect_methods: { ideal: ['NL'] } })
  await german.mount('EUR')
  expect(german.offered()).toEqual([])
  expect(() => german.select()).toThrow()
})

test("local methods follow each method's currency, amount and country", async () => {
  const all = { eps: ['AT'], p24: ['PL'], blik: ['PL'], twint: ['CH'], wero: ['BE', 'DE', 'FR', 'LU', 'NL'], ideal: ['NL'], sepa_debit: ['AT', 'DE', 'NL', 'PL'] }
  const austrian = setup({ stripe_generation: '4', shopper_country: 'AT', connect_methods: all })
  await austrian.mount('EUR')
  expect(austrian.offered()).toEqual(['eps', 'sepa_debit'])
  expect(austrian.line('eps')).toBe('bank_redirect')
  // EPS starts at EUR 1.00; the debit at EUR 0.50.
  austrian.stripe.update(99, 'EUR')
  expect(austrian.offered()).toEqual(['sepa_debit'])
  const polish = setup({ stripe_generation: '4', shopper_country: 'PL', connect_methods: all })
  await polish.mount('PLN')
  // The shopper's own method first: BLIK, then Przelewy24.
  expect(polish.offered()).toEqual(['blik', 'p24'])
  expect([polish.line('blik'), polish.line('p24')]).toEqual(['blik_line', 'bank_redirect'])
  polish.stripe.update(2500, 'EUR')
  expect(polish.offered()).toEqual(['p24', 'sepa_debit'])
  polish.stripe.update(199, 'PLN')
  expect(polish.offered()).toEqual([])
  const swiss = setup({ stripe_generation: '4', shopper_country: 'CH', connect_methods: all })
  await swiss.mount('CHF')
  expect(swiss.offered()).toEqual(['twint'])
  expect(swiss.line('twint')).toBe('app_confirm')
  swiss.stripe.update(500001, 'CHF')
  expect(swiss.offered()).toEqual([])
  const french = setup({ stripe_generation: '4', shopper_country: 'FR', connect_methods: all })
  await french.mount('EUR')
  expect(french.offered()).toEqual(['wero'])
  expect(french.line('wero')).toBe('app_confirm')
  // In the Netherlands iDEAL is "iDEAL | Wero": Wero is not listed twice.
  const dutch = setup({ stripe_generation: '4', shopper_country: 'NL', connect_methods: all })
  await dutch.mount('EUR')
  expect(dutch.offered()).toEqual(['ideal', 'sepa_debit'])
  const dutchWero = setup({ stripe_generation: '4', shopper_country: 'NL', connect_methods: { wero: ['NL'] } })
  await dutchWero.mount('EUR')
  expect(dutchWero.offered()).toEqual(['wero'])
  french.select()('wero')
  await expect(french.stripe.paymentData({ country: 'FR' })).resolves.toEqual({ merqa_confirmation_token: 'ctoken_test', merqa_stripe_method_type: 'wero', merqa_stripe_generation: '4' })
})

test('blik collects a six-digit code without a Stripe element', async () => {
  const { stripe, mount, select, root, elements, createConfirmationToken, createPaymentMethod } = setup({ stripe_generation: '5', shopper_country: 'PL', connect_methods: { blik: ['PL'] } })
  await mount('PLN')
  const mounted = elements.mock.calls.length
  select()('blik')
  const shown = (node: Field): Field[] => [node, ...node.children.flatMap(shown)]
  const input = shown(root).find(node => node.tag === 'input' && node.attributes.autocomplete === 'one-time-code')
  if (!input) throw new Error('No BLIK code field')
  // A visible field with its own label, the numeric keyboard and one-time-code autofill; no Stripe element behind it.
  expect(input.attributes).toMatchObject({ inputmode: 'numeric', maxlength: '7', placeholder: 'blik_code' })
  expect(shown(root).some(node => node.tag === 'label' && node.attributes.for === input.attributes.id && node.textContent === 'blik_code')).toBe(true)
  input.value = '123 456'
  await expect(stripe.paymentData({ country: 'PL' })).resolves.toEqual({ merqa_stripe_method_type: 'blik', merqa_blik_code: '123456', merqa_stripe_generation: '5' })
  expect(elements.mock.calls.length).toBe(mounted)
  expect(createConfirmationToken).not.toHaveBeenCalled()
  expect(createPaymentMethod).not.toHaveBeenCalled()
  // Not approved: the page asks for a new code in its own words and the used one is cleared.
  expect(stripe.failure?.()).toBe('blik_failed')
  expect(input.value).toBe('')
  for (const typed of ['', '12345', '1234567', '12a456']) {
    input.value = typed
    input.focused = false
    await expect(stripe.paymentData({ country: 'PL' })).rejects.toThrow('blik_code_invalid')
    expect(input.focused).toBe(true)
  }
  // Back to card and wallets: the card element mounts again and pays as before.
  select()('')
  await expect(stripe.paymentData({ country: 'PL' })).resolves.toEqual({ merqa_payment_method: 'pm_card', merqa_stripe_generation: '5' })
  expect(stripe.failure?.()).toBeUndefined()
})

test('blik shows its errors at the code field and stays selected after a reload', async () => {
  const storage = memoryStorage()
  const shown = (node: Field): Field[] => [node, ...node.children.flatMap(shown)]
  const page = () => {
    const made = setup({ stripe_generation: '5', shopper_country: 'PL', connect_methods: { blik: ['PL'], p24: ['PL'] } })
    vi.stubGlobal('sessionStorage', storage)
    return made
  }
  const first = page()
  await first.mount('PLN')
  first.select()('blik')
  const field = () => shown(first.root).find(node => node.tag === 'input' && node.attributes.autocomplete === 'one-time-code')!
  const error = () => shown(first.root).find(node => node.attributes.id === 'merqa-blik-code-error')!
  // A malformed code: said at the field, which keeps focus.
  field().value = '12'
  await expect(first.stripe.paymentData({ country: 'PL' })).rejects.toThrow('blik_code_invalid')
  expect([error().textContent, field().attributes['aria-invalid'], field().attributes['aria-describedby'], field().focused]).toEqual(['blik_code_invalid', 'true', 'merqa-blik-code-error', true])
  field().value = '123456'
  await first.stripe.paymentData({ country: 'PL' })
  expect(error().textContent).toBe('')
  // Stripe refused it: the field says so, is empty and ready for a new code.
  field().focused = false
  expect(first.stripe.failure?.()).toBe('blik_failed')
  expect([error().textContent, field().value, field().attributes['aria-invalid'], field().focused]).toEqual(['blik_failed', '', 'true', true])
  // A new code is sent, then a reload while the banking app decides: BLIK is still the chosen method and the page knows a code is in flight.
  expect(first.stripe.awaitingCode?.()).toBe(false)
  field().value = '654321'
  await first.stripe.paymentData({ country: 'PL' })
  const second = page()
  await second.mount('PLN')
  expect(second.stripe.awaitingCode?.()).toBe(true)
  expect(shown(second.root).some(node => node.tag === 'input' && node.attributes.autocomplete === 'one-time-code')).toBe(true)
  expect(shown(second.root).find(node => node.attributes.type === 'radio' && node.attributes.value === 'blik')?.checked).toBe(true)
  // A result (paid, or the store says it failed) forgets it too.
  second.stripe.settled?.()
  expect(second.stripe.awaitingCode?.()).toBe(false)
  storage.setItem('merqa-stripe-blik-sent', '1')
  expect(second.stripe.failure?.()).toBe('blik_failed')
  expect(second.stripe.awaitingCode?.()).toBe(false)
  storage.setItem('merqa-stripe-blik-sent', '1')
  // Paying another way forgets it.
  second.select()('p24')
  await second.stripe.paymentData({ country: 'PL' })
  const third = page()
  await third.mount('PLN')
  expect(third.stripe.awaitingCode?.()).toBe(false)
})

test('mollie methods are listed in the API order with one plain line each', async () => {
  class Node {
    children: Node[] = []; attributes: Record<string, string> = {}; className = ''; textContent = ''; checked = false; change?: () => void
    constructor(readonly tag: string) {}
    setAttribute(name: string, value: string) { this.attributes[name] = value }
    append(...nodes: Node[]) { this.children.push(...nodes) }
    replaceChildren(...nodes: Node[]) { this.children = nodes }
    addEventListener(name: string, run: () => void) { if (name === 'change') this.change = run }
  }
  vi.stubGlobal('document', { createElement: (tag: string) => new Node(tag) })
  const all = (node: Node): Node[] => [node, ...node.children.flatMap(all)]
  const methods = [
    { id: 'ideal', title: 'iDEAL', delayed: false, minimum: '0.01', maximum: '50000.00', currency: 'EUR' },
    { id: 'bancontact', title: 'Bancontact', delayed: false, minimum: '0.02', maximum: '50000.00', currency: 'EUR' },
    { id: 'creditcard', title: 'Card', delayed: false, minimum: '0.01', maximum: '2000.00', currency: 'EUR' },
    { id: 'applepay', title: 'Apple Pay', delayed: false, minimum: '0.01', maximum: '2000.00', currency: 'EUR' },
    { id: 'banktransfer', title: 'Bank transfer', delayed: true, minimum: '0.01', maximum: null, currency: 'EUR' },
  ]
  const draw = async (scope: unknown, amount = 2500, list: unknown[] = methods) => {
    vi.stubGlobal('window', scope)
    const mollie = providers((key) => 'T:' + key).mollie!
    const root = new Node('div')
    // The form names the merchant's choice only; the cart's own list (checkout.mollie_methods) arrives with the first update.
    const form = (list as { id: string; title: string; delayed: boolean }[]).map(({ id, title, delayed }) => ({ id, title, delayed }))
    await mollie.mount(root as unknown as HTMLElement, { methods: form, cart_methods: list, mollie_generation: '4', mode: 'test' }, amount, 'EUR')
    const radios = () => all(root).filter((n) => n.tag === 'input')
    const rows = () => all(root).filter((n) => n.tag === 'label').map((label) => all(label).filter((n) => n.className.startsWith('merqa-co-tile__title') || n.className.startsWith('merqa-co-tile__detail')).map((n) => n.textContent))
    return { mollie, root, radios, rows, group: () => root.children[0]! }
  }
  // Not Safari: no Apple Pay. The API's order, names and one line each.
  const page = await draw({})
  expect(page.rows()).toEqual([
    ['iDEAL | Wero', 'T:bank_redirect'], ['Bancontact', 'T:bank_redirect'], ['T:mollie_card', 'T:mollie_redirect'], ['T:bank_transfer_title', 'T:bank_transfer_line'],
  ])
  expect(page.group().attributes.role).toBe('radiogroup')
  expect(page.radios()[0]!.checked).toBe(true)
  // Choosing bank transfer submits it with the generation.
  const transfer = page.radios().find((r) => r.attributes.value === 'banktransfer')!
  transfer.checked = true
  transfer.change!()
  expect(await page.mollie.paymentData({})).toEqual({ merqa_mollie_method: 'banktransfer', merqa_mollie_generation: '4' })
  expect(all(page.root).filter((n) => n.className.startsWith('merqa-co-option is-selected')).map((n) => n.attributes['data-method'])).toEqual(['banktransfer'])
  // Safari with a card in Wallet: Apple Pay is offered in its place.
  expect((await draw({ ApplePaySession: { canMakePayments: () => true } })).rows().map((r) => r[0])).toEqual(['iDEAL | Wero', 'Bancontact', 'T:mollie_card', 'Apple Pay', 'T:bank_transfer_title'])
  // One method on offer: a single row without a radio group.
  const single = await draw({}, 2500, [methods[4]])
  expect(single.rows()).toEqual([['T:bank_transfer_title', 'T:bank_transfer_line']])
  expect(single.group().className).toBe('merqa-co-tiles merqa-co-tiles--single')
  expect(single.group().attributes.role).toBeUndefined()
  // The cart's list changes after the panel mounted (a new total, another billing country): the list follows.
  page.mollie.update(2500, 'EUR', { country: 'BE', methods: [methods[1], methods[4]] })
  expect(page.rows().map((r) => r[0])).toEqual(['Bancontact', 'T:bank_transfer_title'])
  // A CHF cart whose methods Mollie answered with EUR bounds: offered anyway, bounds only compared in the cart's currency.
  const chf = providers((key) => 'T:' + key).mollie!
  const chfRoot = new Node('div')
  await chf.mount(chfRoot as unknown as HTMLElement, { methods: [], cart_methods: [{ ...methods[2], maximum: '10.00' }, { ...methods[4], currency: 'CHF', maximum: '10.00' }], mollie_generation: '4' }, 2500, 'CHF')
  expect(all(chfRoot).filter((n) => n.className.startsWith('merqa-co-tile__title')).map((n) => n.textContent)).toEqual(['T:mollie_card'])
  // Nothing on offer for this cart: the area says so, and a submit is refused before anything is sent.
  const none = await draw({}, 2500, [])
  expect(all(none.root).map((n) => n.textContent).filter(Boolean)).toEqual(['T:mollie_unavailable_order'])
  await expect(none.mollie.paymentData({})).rejects.toThrow('T:mollie_unavailable_order')
})
