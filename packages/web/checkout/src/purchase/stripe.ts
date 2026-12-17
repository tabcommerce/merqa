// The Preact checkout and React account center use the same Stripe-hosted card
// field. Only a test PaymentMethod ID can leave this module.
type Config = { publishable_key?: string; stripe_account?: unknown }
type Element = { mount(target: HTMLElement): void; destroy(): void }
type Result = { error?: { message?: string }; paymentMethod?: { id: string } }
type Client = {
  elements(): { create(kind: 'card', options: { disableLink: boolean }): Element }
  createPaymentMethod(input: { type: 'card'; card: Element }): Promise<Result>
  handleNextAction(input: { clientSecret: string }): Promise<Result>
}
type Factory = (key: string, options: { locale: string; stripeAccount?: string }) => Client
let loading: Promise<void> | undefined

function load() {
  if (!loading) {
    loading = new Promise<void>((resolve, reject) => {
      const script = document.createElement('script')
      const fail = () => { clearTimeout(timer); script.remove(); reject() }
      const timer = setTimeout(fail, 15000)
      script.onload = () => { clearTimeout(timer); resolve() }
      script.onerror = fail
      script.src = 'https://js.stripe.com/v3/'
      document.head.append(script)
    }).catch(error => { loading = undefined; throw error })
  }
  return loading
}

async function client(config: Config, locale: string, unavailable: string): Promise<Client> {
  const { publishable_key: key, stripe_account } = config
  const sdk = window as { Stripe?: Factory }
  try {
    if (!key?.startsWith('pk_test_')) throw new Error()
    if (!sdk.Stripe) await load()
    const options = typeof stripe_account === 'string' && stripe_account ? { stripeAccount: stripe_account } : {}
    return sdk.Stripe!(key, { locale: locale.split(/[-_]/)[0] || 'auto', ...options })
  } catch { throw new Error(unavailable) }
}

export async function mountCard(target: HTMLElement, config: Config, locale: string, unavailable: string) {
  const stripe = await client(config, locale, unavailable)
  const card = stripe.elements().create('card', { disableLink: true })
  try { card.mount(target) } catch { card.destroy(); throw new Error(unavailable) }
  return {
    async paymentMethod() {
      const result = await stripe.createPaymentMethod({ type: 'card', card }).catch(() => { throw new Error(unavailable) })
      if (!result.paymentMethod?.id.startsWith('pm_')) throw new Error(result.error?.message || unavailable)
      return result.paymentMethod.id
    },
    destroy: () => card.destroy(),
  }
}

export async function authenticate(action: { provider: string; data: Record<string, string> }, locale: string, unavailable: string, config: Config = {}) {
  if (action.provider !== 'stripe' || !action.data?.client_secret) throw new Error(unavailable)
  const stripe = await client(action.data.publishable_key ? action.data : config, locale, unavailable)
  const result = await stripe.handleNextAction({ clientSecret: action.data.client_secret })
  if (result.error) throw new Error(result.error.message || unavailable)
}
