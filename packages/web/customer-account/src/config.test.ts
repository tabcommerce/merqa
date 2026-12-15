import { describe, expect, it } from 'vitest'

import { configFrom } from './config'

describe('page config', () => {
  it("takes the Order status page's blocks from the shell, none when it has none", () => {
    const block = { type: 'static_content' as const, heading: 'Returns', content: '<p>Free returns</p>', style: 'border_box' as const }
    expect(configFrom({ order_status_blocks: [block] }).order_status_blocks).toEqual([block])
    expect(configFrom({}).order_status_blocks).toEqual([])
    expect(configFrom({ order_status_blocks: null as never }).order_status_blocks).toEqual([])
  })
})
