import { describe, expect, it, vi } from 'vitest'

import { fetchRefreshed, inertPage, shellRefreshURL } from './preview-refresh'

describe('preview refresh in place', () => {
  it('asks for the page with the overlay sequence and retries while it is pending', async () => {

    const answers = [409, 409, 200]
    const fetcher = vi.fn(async () => {
      const status = answers.shift()!
      return new Response(status === 200 ? '<html>fresh</html>' : '', { status })
    })
    const wait = vi.fn(async () => {})
    expect(await fetchRefreshed('/checkout/?__merqa_seq=7', fetcher, wait)).toBe('<html>fresh</html>')
    expect(fetcher).toHaveBeenCalledTimes(3)
    expect(fetcher.mock.calls[0]).toEqual(['/checkout/?__merqa_seq=7', { credentials: 'same-origin', cache: 'no-store' }])
    expect(wait).toHaveBeenCalledTimes(2)
  })

  it('gives up (and lets the page reload) on errors or an overlay that never arrives', async () => {
    const wait = async () => {}
    expect(await fetchRefreshed('/x', async () => new Response('', { status: 500 }), wait)).toBeNull()
    expect(await fetchRefreshed('/x', async () => { throw new Error('offline') }, wait)).toBeNull()
    const pending = vi.fn(async () => new Response('', { status: 409 }))
    expect(await fetchRefreshed('/x', pending, wait)).toBeNull()
    expect(pending.mock.calls.length).toBeLessThanOrEqual(20)
  })

  it('parses the fresh page with its styles inert, so this page\'s style policy reports nothing', () => {
    const html = '<!doctype html><html><head><style nonce="new">:root{--brand:red}</style></head><body><header class="h" style="--w:1px"><a class="s">Shop</a></header><div id="r" data-config="{&#34;style&#34;:1}">a style= b</div></body></html>'
    const inert = inertPage(html)
    expect(inert).not.toMatch(/<\/?style\b/i)
    expect(inert).not.toMatch(/<[^>]*\sstyle=/i)
    expect(inert).toContain('>a style= b</div>')
    expect(inert).toContain('<script type="text/plain" data-merqa-style nonce="new">:root{--brand:red}</script>')
    expect(inert).toContain('<header class="h" data-merqa-style="--w:1px">')
    expect(inert).toContain('data-config="{&#34;style&#34;:1}"')
  })
})

it('keeps shell refreshes on the active preview session', () => {
  const page = 'https://shop.test:9443/__preview/abc/checkout/'
  expect(shellRefreshURL(page + '?__merqa_seq=2', page)).toBe(page + '?__merqa_seq=2')
  expect(shellRefreshURL('/checkout/', page)).toBeNull()
  expect(shellRefreshURL(page, page)).toBe(page)
  expect(shellRefreshURL('https://outside.test/', page)).toBeNull()
  expect(shellRefreshURL('/__preview/other/', page)).toBeNull()
})
