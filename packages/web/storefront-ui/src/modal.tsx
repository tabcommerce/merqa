import * as DialogPrimitive from '@radix-ui/react-dialog'
import { useRef, type ReactNode } from 'react'

import { Button } from './button'
import { cn } from './cn'
import { word } from './words'

export type ModalAction = { content: ReactNode; onAction: () => void; destructive?: boolean; disabled?: boolean; loading?: boolean }

export type ModalProps = {
  open: boolean
  title: ReactNode
  children: ReactNode
  onClose: () => void
  primaryAction: ModalAction
  secondaryActions?: ModalAction[]
}

/** A dialog over the page: one question, its content and its actions. */
export function Modal({ children, onClose, open, primaryAction, secondaryActions = [], title }: ModalProps) {
  // Whatever had focus when the dialog opened gets it back on close. Read during the render that
  // opens it, before its focus scope moves focus inside.
  const returnFocus = useRef<HTMLElement | null>(null)
  const wasOpen = useRef(false)
  if (open && !wasOpen.current && typeof document !== 'undefined') {
    const active = document.activeElement
    returnFocus.current = active instanceof HTMLElement && active !== document.body ? active : null
  }
  wasOpen.current = open

  return (
    <DialogPrimitive.Root open={open} onOpenChange={(next) => { if (!next) onClose() }}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="loom-Modal__Overlay" />
        <div className={cn('loom-Modal__Container', !open && 'loom-Modal__Container--closing')}>
          <DialogPrimitive.Content
            aria-modal="true"
            aria-describedby={undefined}
            // The dialog itself, not its first control: a screen reader announces the title, and no
            // button opens wearing a focus ring.
            onOpenAutoFocus={(event) => {
              event.preventDefault()
              ;(event.target as HTMLElement | null)?.focus({ preventScroll: true })
            }}
            onCloseAutoFocus={(event) => {
              const target = returnFocus.current
              returnFocus.current = null
              if (!target?.isConnected) return
              event.preventDefault()
              target.focus({ preventScroll: true })
            }}
            className="loom-Modal__Dialog loom-Modal loom-Modal--sizeMedium"
          >
            <header className="loom-Modal__Header">
              <DialogPrimitive.Title className="loom-Modal__Title">{title}</DialogPrimitive.Title>
              <DialogPrimitive.Close asChild>
                <button type="button" aria-label={word('modal.close')} className="loom-Modal__CloseButton">
                  <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false">
                    <path d="m4.75 4.75 6.5 6.5" />
                    <path d="m4.75 11.254 6.5-6.504" />
                  </svg>
                </button>
              </DialogPrimitive.Close>
            </header>
            <div className="loom-Modal__Body">{children}</div>
            <footer className="loom-Modal__Footer">
              <div className="loom-Modal__FooterContent" />
              <div className="loom-Modal__FooterActions">
                {secondaryActions.map((action, i) => <ActionButton action={action} key={i} />)}
                <ActionButton action={primaryAction} primary />
              </div>
            </footer>
          </DialogPrimitive.Content>
        </div>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  )
}

Modal.Section = function Section({ children }: { children: ReactNode }) {
  return <section className="loom-Modal__Section">{children}</section>
}

function ActionButton({ action, primary }: { action: ModalAction; primary?: boolean }) {
  return (
    <Button critical={action.destructive} disabled={action.disabled} loading={action.loading} variant={primary ? 'primary' : 'secondary'} onClick={action.onAction}>
      {action.content}
    </Button>
  )
}
