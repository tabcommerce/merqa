import * as PopoverPrimitive from '@radix-ui/react-popover'
import type { ReactElement, ReactNode } from 'react'

/** A floating panel below its activator. The page holds whether it is open. */
export function Popover({ activator, active, children, onClose, preferredAlignment = 'left' }: { activator: ReactElement; active: boolean; children: ReactNode; onClose: () => void; preferredAlignment?: 'left' | 'right' }) {
  return (
    <PopoverPrimitive.Root open={active} onOpenChange={(open) => { if (!open) onClose() }}>
      <PopoverPrimitive.Trigger asChild>{activator}</PopoverPrimitive.Trigger>
      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Content align={preferredAlignment === 'right' ? 'end' : 'start'} className="loom-Popover__Content" side="bottom" sideOffset={8}>
          {children}
        </PopoverPrimitive.Content>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  )
}
