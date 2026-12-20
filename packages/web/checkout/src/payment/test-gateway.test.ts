import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { paysOnEnter } from '../element/enter'
import * as M from '../model'
import { Mounted } from '../ui/PaymentMethods'
import type { PaymentMethod } from '../types'
import { hosts, providers } from './providers'

// The built-in test gateway's form: card number 1 approves, 2 declines, 3 is a gateway error. Nothing typed here may
// reach the store but that one digit.
class Node {
  value = ''
  textContent = ''
  className = ''
  disabled = false
  focused = 0
  children: Node[] = []
  attributes: Record<string, string> = {}
  listeners: Record<string, ((event: object) => void)[]> = {}
  constructor(readonly tag: string) {}
  setAttribute(name: string, value: string) { this.attributes[name] = value }
  removeAttribute(name: string) { delete this.attributes[name] }
  get firstChild() { return this.children[0] }
  append(...children: Node[]) { this.children.push(...children) }
  replaceChildren(...children: Node[]) { this.children = children }
  addEventListener(name: string, run: (event: object) => void) { (this.listeners[name] ||= []).push(run) }
  fire(name: string, event: object = {}) { for (const run of this.listeners[name] || []) run(event) }
  // A disabled input cannot take focus, as in a browser.
  focus() { if (!this.disabled) this.focused++ }
  select() {}
  scrollIntoView() {}
}

beforeEach(() => {
  vi.useFakeTimers({ now: new Date('2026-12-20T12:00:00Z') })
  vi.stubGlobal('document', { createElement: (tag: string) => new Node(tag) })
})
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals() })

const method: PaymentMethod = { id: 'merqa_test', title: 'Test payment', description: '', has_fields: true, component: 'test', config: { test_mode: true } }

async function form() {
  const components = providers((key) => key)
  const [offered] = M.paymentMethods({ payment_methods: [method] }, { payment_methods: ['merqa_test'] }, hosts(components))
  const mounted = new Mounted(components)
  mounted.sync([offered!])
  const root = new Node('div')
  mounted.entries.merqa_test = { method: offered!, ready: components.test!.mount(root as unknown as HTMLElement, method.config!, 2500, 'USD') }
  await mounted.entries.merqa_test.ready
  const all = (node: Node): Node[] => [node, ...node.children.flatMap(all)]
  const inputs = all(root).filter((node) => node.tag === 'input')
  const [number, name, expiry, code] = inputs as [Node, Node, Node, Node]
  const type = (input: Node, value: string) => { input.value = value; input.fire('input') }
  const fill = (values: { number?: string; name?: string; expiry?: string; code?: string } = {}) => {
    type(number, values.number ?? '1'); type(name, values.name ?? 'Ada Example'); type(expiry, values.expiry ?? '12/30'); type(code, values.code ?? '123')
  }
  const error = (input: Node) => all(root).find((node) => node.tag === 'p' && node.attributes.id === input.attributes.id + '-error')!.textContent
  return { inputs, number, name, expiry, code, type, fill, error, pay: () => mounted.collect('merqa_test', {}) }
}

test('the test method offered with its fields mounts a number, a name, an expiry and a security code', async () => {
  const { inputs } = await form()
  expect(inputs).toHaveLength(4)
})

test.each(['1', '2', '3'])('only the result %s is sent, never a field', async (result) => {
  const { fill, pay } = await form()
  fill({ number: result })
  expect(await pay()).toEqual([{ key: 'merqa_test_result', value: result }])
})

test.each(['4', '0', 'x', '12', '1234 5678 9012 3456', '4242424242424242'])('the number field refuses %s and empties', async (typed) => {
  const { number, type, fill, error, pay } = await form()
  fill()
  type(number, typed)
  expect(number.value).toBe('')
  expect(error(number)).toBe('test_bad_number')
  await expect(pay()).rejects.toThrow('test_bad_number')
  // A right number takes the message away.
  type(number, '2')
  expect(error(number)).toBe('')
  expect(number.attributes['aria-invalid']).toBe('false')
})

test.each([
  ['number', { number: '' }, 'test_bad_number'], ['name', { name: '  ' }, 'test_bad_name'],
  ['expiry', { expiry: '' }, 'test_bad_expiry'], ['expiry', { expiry: '11/26' }, 'test_bad_expiry'], ['expiry', { expiry: '13/30' }, 'test_bad_expiry'], ['expiry', { expiry: '00/30' }, 'test_bad_expiry'], ['expiry', { expiry: '99' }, 'test_bad_expiry'], ['expiry', { expiry: '12' }, 'test_bad_expiry'],
  ['code', { code: '12' }, 'test_bad_cvv'],
] as const)('a wrong %s %j stops the payment at its field', async (field, values, message) => {
  const checkout = await form()
  checkout.fill(values)
  const input = checkout[field]
  // The page locks the fields while it pays and unlocks them after the refusal: focus waits for that.
  for (const node of checkout.inputs) node.disabled = true
  await expect(checkout.pay()).rejects.toThrow(message)
  for (const node of checkout.inputs) node.disabled = false
  vi.runAllTimers()
  expect(input.focused).toBe(1)
  expect(input.attributes['aria-invalid']).toBe('true')
  expect(checkout.error(input)).toBe(message)
  expect(input.attributes['aria-describedby']).toContain(input.attributes.id + '-error')
  checkout.fill()
  await expect(checkout.pay()).resolves.toHaveLength(1)
  expect(input.attributes['aria-invalid']).toBe('false')
})

test('the current month is not expired, and the code keeps three digits', async () => {
  const { fill, code, pay } = await form()
  fill({ expiry: '12/26', code: '12a3456' })
  expect(code.value).toBe('123')
  await expect(pay()).resolves.toHaveLength(1)
})

test('the fields stay out of a theme form and of browser autofill', async () => {
  const { inputs } = await form()
  for (const input of inputs) {
    // Without a name no form submits it.
    expect(input.attributes).not.toHaveProperty('name')
    expect(input.attributes.autocomplete).toBe('off')
  }
})

test("Enter in a test field pays from the theme's payment element; other keys and fields do not", () => {
  expect(paysOnEnter({ key: 'Enter', target: { id: 'merqa-test-number' } })).toBe(true)
  expect(paysOnEnter({ key: 'a', target: { id: 'merqa-test-number' } })).toBe(false)
  expect(paysOnEnter({ key: 'Enter', target: { id: 'merqa-blik-code' } })).toBe(false)
  expect(paysOnEnter({ key: 'Enter', target: null })).toBe(false)
})

test('an order with nothing to pay asks for no test card, and the fields mount again when it costs something', () => {
  const components = providers((key) => key)
  const mounted = new Mounted(components)
  const offer = (needs_payment: boolean) => M.paymentMethods({ payment_methods: [method] }, { payment_methods: ['merqa_test'], needs_payment }, hosts(components))
  expect(offer(true)).toEqual([method])
  const [free] = offer(false)
  expect(free).toMatchObject({ id: 'merqa_test', title: 'Test payment', has_fields: false })
  expect(free!.component).toBeUndefined()
  mounted.sync(offer(true))
  mounted.entries.merqa_test = { method, ready: Promise.resolve() }
  mounted.sync(offer(true))
  expect(mounted.entries).toHaveProperty('merqa_test')
  // The fields left the page: the next ones mount anew.
  mounted.sync([free!])
  expect(mounted.entries).toEqual({})
})

test('rechecks values supplied without an input event', async () => {
  const { fill, expiry, code, pay } = await form()
  fill()
  expiry.value = '99/99'
  await expect(pay()).rejects.toThrow('test_bad_expiry')
  fill()
  code.value = 'abc'
  await expect(pay()).rejects.toThrow('test_bad_cvv')
})
