import { Check, Copy, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

import { Button } from './button'
import { Tooltip } from './tooltip'
import { word } from './words'

/** How long the check (or the error mark) stays before the copy icon returns. */
const RESET_MS = 1600

/** Uses the Clipboard API, and a hidden textarea where it is missing (an insecure origin) or refused (a sandboxed frame). */
async function copyToClipboard(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
  } catch (error) {
    if (!copyWithTextarea(text)) throw error
  }
}

function copyWithTextarea(text: string) {
  // Selecting the textarea moves focus; it goes back to the button afterwards.
  const previous = document.activeElement as HTMLElement | null
  const area = document.createElement('textarea')
  area.value = text
  area.readOnly = true
  area.setAttribute('aria-hidden', 'true')
  area.style.cssText = 'position:fixed;top:0;left:-9999px;opacity:0'
  document.body.append(area)
  area.focus({ preventScroll: true })
  area.select()
  let copied = false
  try { copied = document.execCommand('copy') } catch { /* reported as a failed copy */ }
  area.remove()
  previous?.focus?.()
  return copied
}

const glyph = { size: 16, strokeWidth: 1.5, 'aria-hidden': true } as const

/** Copies a value: the icon turns into a check, or a cross when the browser refused, and the outcome is announced. */
export function CopyButton({ accessibilityLabel, value }: { accessibilityLabel: string; value: string }) {
  // `run` restarts the timer when the button is pressed again while it still confirms.
  const [{ state, run }, setStatus] = useState<{ state: 'idle' | 'copied' | 'error'; run: number }>({ state: 'idle', run: 0 })
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  useEffect(() => {
    if (state === 'idle') return
    const timer = window.setTimeout(() => setStatus((now) => ({ ...now, state: 'idle' })), RESET_MS)
    return () => window.clearTimeout(timer)
  }, [state, run])

  const copy = async () => {
    const next = await copyToClipboard(value).then(() => 'copied' as const, () => 'error' as const)
    if (mounted.current) setStatus((now) => ({ state: next, run: now.run + 1 }))
  }
  const outcome = state === 'copied' ? word('common.copied') : state === 'error' ? word('copyButton.failed') : ''
  const name = outcome || accessibilityLabel
  const on = (shown: typeof state) => (state === shown ? '' : undefined)

  return (
    <>
      <Tooltip content={name}>
        <Button
          variant="tertiary"
          size="micro"
          className="loom-CopyButton"
          data-state={state}
          aria-label={name}
          icon={
            <span className="loom-CopyButton__Morph" aria-hidden="true">
              <span className="loom-CopyButton__Layer" data-on={on('idle')}><Copy {...glyph} /></span>
              <span className="loom-CopyButton__Layer loom-CopyButton__Done" data-on={on('copied')}><Check {...glyph} /></span>
              <span className="loom-CopyButton__Layer loom-CopyButton__Failed" data-on={on('error')}><X {...glyph} /></span>
            </span>
          }
          onClick={(event) => {
            // Keeps the tooltip open (Radix closes it on click), so a key press reads "Copied" in place.
            event.preventDefault()
            void copy()
          }}
        />
      </Tooltip>
      <span className="loom-CopyButton__VisuallyHidden" role="status" aria-live="polite">{outcome}</span>
    </>
  )
}
