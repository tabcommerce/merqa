import assert from 'node:assert/strict'
import { test } from 'node:test'

import { checkCatalog, checkComposition, checkFormatCalls, checkHelpText, checkLiterals, collect, extract, hasZhSpacingProblem } from './check-i18n.mjs'

const source = `
import { msg, t } from '@project-w/i18n'
import { rich } from '@project-w/i18n/react'
const LABEL = msg('Orders')
export function Page({ count, name }) {
  return <AppPage title={t('Settings')} primaryAction={{ content: t('Save'), onAction }}>
    <p>{t('Hello {name}', { name })}</p>
    <p>{t.plural('{count} item', '{count} items', count)}</p>
    <p>{t('Open', undefined, { context: 'status' })}</p>
    <p>{rich('Read the {guide}', { guide: <a>{t('guide')}</a> })}</p>
    <Badge>{t(LABEL)}</Badge>
    <span>Merqa</span> · {count}
  </AppPage>
}
`

const legacy = `
export function Old() {
  const actions = [{ content: 'Discard', status: 'draft' }]
  return <Card title="Shipping">
    <p>Nothing here yet.</p>
    {'Literal child'}
    <Input label={'Name'} error="Enter a name." />
    {/* i18n-ignore */}
    <code>merqa_session</code>
  </Card>
}
`

test('extracts messages and untranslated literals', () => {
  const { messages, literals } = extract('a.tsx', source)
  assert.deepEqual(messages.map((m) => m.key).sort(), ['Hello {name}', 'Open@@status', 'Orders', 'Read the {guide}', 'Save', 'Settings', 'guide', '{count} items'].sort())
  assert.deepEqual(literals, [])
  const old = extract('b.tsx', legacy)
  assert.deepEqual(old.messages, [])
  assert.deepEqual(old.literals.map((l) => l.text), ['Discard', 'Shipping', 'Nothing here yet.', 'Literal child', 'Name', 'Enter a name.'])
})

test('rejects incomplete catalogs and untranslated literals', () => {
  const { messages, problems } = collect([{ path: 'a.tsx', ...extract('a.tsx', source) }])
  assert.deepEqual(problems, [])
  const complete = {
    Orders: 'Bestellungen', Settings: 'Einstellungen', Save: 'Speichern', 'Hello {name}': 'Hallo {name}',
    '{count} items': { one: '{count} Artikel', other: '{count} Artikel' }, 'Open@@status': 'Offen',
    'Read the {guide}': 'Lies die {guide}', guide: 'Anleitung',
  }
  assert.deepEqual(checkCatalog('de', messages, complete), [])

  const { Save, ...withoutSave } = complete
  assert.deepEqual(checkCatalog('de', messages, withoutSave), ['de: missing: "Save"'])
  assert.deepEqual(checkCatalog('de', messages, { ...complete, Gone: 'Weg' }), ['de: stale: "Gone"'])
  assert.deepEqual(checkCatalog('de', messages, { ...complete, 'Hello {name}': 'Hallo' }), ['de: placeholders differ: "Hello {name}"'])
  assert.deepEqual(checkCatalog('de', messages, { ...complete, '{count} items': { other: '{count} Artikel' } }), ['de: plural form one missing: "{count} items"'])
  assert.deepEqual(checkCatalog('de', messages, { ...complete, '{count} items': '{count} Artikel' }), ['de: plural, needs forms one/other: "{count} items"'])
  assert.deepEqual(checkCatalog('de', messages, { ...complete, '{count} items': { one: '{n} Artikel', other: '{count} Artikel' } }), ['de: plural form one has unknown placeholders: "{count} items"'])
  // Chinese needs only "other"; French "many" falls back to "other".
  assert.deepEqual(checkCatalog('zh-CN', messages, { ...complete, '{count} items': { other: '{count} 件' } }), [])
  assert.deepEqual(checkCatalog('fr', messages, { ...complete, '{count} items': { one: '{count} article', other: '{count} articles' } }), [])

  // The same English used as text and as a plural cannot share one key.
  const mixed = collect([{ path: 'a.tsx', ...extract('a.tsx', source) }, { path: 'c.tsx', ...extract('c.tsx', `t('{count} items')`) }])
  assert.deepEqual(mixed.problems, ['c.tsx: "{count} items" is used both as text and as a plural'])

  const files = [
    { path: 'a.tsx', ...extract('a.tsx', source) },
    { path: 'b.tsx', ...extract('b.tsx', legacy) },
  ]
  assert.deepEqual(checkLiterals(files, ['b.tsx']), [])
  const outside = checkLiterals(files, [])
  assert.equal(outside.length, 6)
  assert.match(outside[0], /^b\.tsx:3: untranslated "Discard"$/)
  assert.deepEqual(checkLiterals(files, ['a.tsx', 'b.tsx']), ['a.tsx: in the i18n baseline without untranslated text; remove it from scripts/ci/i18n-baseline.json'])
})

test('zh-CN puts a space between CJK and Latin', () => {
  assert.equal(hasZhSpacingProblem('查看Orders'), true)
  assert.equal(hasZhSpacingProblem('共3个'), true)
  assert.equal(hasZhSpacingProblem('按 100 % 显示'), true)
  assert.equal(hasZhSpacingProblem('最多 {max} %'), true)
  assert.equal(hasZhSpacingProblem('查看 Orders'), false)
  assert.equal(hasZhSpacingProblem('共 3 个'), false)
  assert.equal(hasZhSpacingProblem('请输入 0–{max}%。'), false)
  assert.equal(hasZhSpacingProblem('按 100% 显示'), false)
  assert.equal(hasZhSpacingProblem('已将{count}位客户'), false)

  const { messages } = collect([{ path: 'zh.tsx', ...extract('zh.tsx', `t('View orders')\nt.plural('{count} item', '{count} items', count)`) }])
  assert.deepEqual(
    checkCatalog('zh-CN', messages, { 'View orders': '查看Orders', '{count} items': { other: '{count}件' } }),
    ['zh-CN: zh-CN spacing: "View orders"'],
  )
  assert.deepEqual(
    checkCatalog('zh-CN', messages, { 'View orders': '查看 Orders', '{count} items': { other: '共{count}个' } }),
    [],
  )
  assert.deepEqual(
    checkCatalog('zh-CN', messages, { 'View orders': '查看 Orders', '{count} items': { other: '共3个' } }),
    ['zh-CN: zh-CN spacing: "{count} items"'],
  )

  const helpSample = `
    export function Fields() {
      return <>
        <Input helpText={t('One two three four five six seven eight nine ten eleven twelve thirteen.')} />
        <Input helpText={t('One two three four five six seven eight nine ten eleven twelve.')} />
        {/* i18n-ignore */}
        <Input helpText={t('One two three four five six seven eight nine ten eleven twelve thirteen fourteen.')} />
      </>
    }
  `
  const extractedHelp = extract('help.tsx', helpSample)
  assert.deepEqual(checkHelpText([{ path: 'help.tsx', ...extractedHelp }]), ['help.tsx:4: helpText has 13 words (max 12)'])

  const compositionBad = `
    const a = t('Delete ') + name
    const b = \`\${t('Error')}: \${detail}\`
    const c = t(\`Delete \${name}\`)
    const d = t('a' + detail)
    const e = t(getLabel())
  `
  assert.equal(checkComposition([{ path: 'comp.ts', ...extract('comp.ts', compositionBad) }]).length, 5)

  const compositionGood = `
    const LABEL = msg('Orders')
    const MAP = { US: msg('State') }
    const a = t('Delete {name}', { name })
    const b = t(LABEL)
    const c = t(MAP[country] ?? msg('State/province'))
  `
  assert.deepEqual(checkComposition([{ path: 'ok.ts', ...extract('ok.ts', compositionGood) }]), [])

  const formatBad = `
    const a = new Intl.NumberFormat('en-US').format(10)
    const b = count.toLocaleString('en-US')
    const c = now.toLocaleDateString()
    // i18n-ignore
    const ignored = now.toLocaleTimeString()
  `
  assert.equal(checkFormatCalls([{ path: 'fmt.ts', ...extract('fmt.ts', formatBad) }]).length, 3)
  assert.deepEqual(checkFormatCalls([{ path: 'ok.ts', ...extract('ok.ts', `const x = money(10, 'USD')`) }]), [])
})
