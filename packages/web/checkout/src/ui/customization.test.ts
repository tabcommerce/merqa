// What the shopper chose for a line, on the checkout, the final review, the pay page and the confirmation alike.
import { expect, it } from 'vitest'
import { customizationText } from './CustomizationFields'

it('names an uploaded file, never its path or its bytes', () => {
  expect(customizationText('logo.pdf')).toBe('logo.pdf')
  expect(customizationText('upload:logo.pdf|JVBERi0xLjQ=')).toBe('logo.pdf')
  expect(customizationText('upload:C:\\fakepath\\my logo.png|AAAA')).toBe('my logo.png')
  expect(customizationText('upload:../../etc/logo.png|AAAA')).toBe('logo.png')
})

it('drops characters that hide or reorder a name, and keeps the shopper’s own text', () => {
  expect(customizationText('bill\u202Efdp.exe\u0000')).toBe('billfdp.exe')
  for (const text of ['Ann & Bob <3', 'line one\nline two', 'a/b | c', 'upload: my logo comes later','\u0645\u0631\u062D\u0628\u0627', '\u{1F468}\u200D\u{1F469}\u200D\u{1F467}']) expect(customizationText(text)).toBe(text)
})
