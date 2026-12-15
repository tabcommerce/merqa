import * as TooltipPrimitive from '@radix-ui/react-tooltip'
import { createContext, type ReactElement, type ReactNode } from 'react'

/** True for the element a Tooltip wraps, so an icon-only Button inside one does not add its own on top. */
export const TooltipTriggerContext = createContext(false)

/** A short definition beside the control it names, on hover or focus. It holds no controls. */
export function Tooltip({ children, content }: { content: ReactNode; children: ReactElement }) {
  return (
    <TooltipTriggerContext.Provider value={true}>
      <TooltipPrimitive.Provider delayDuration={300}>
        <TooltipPrimitive.Root delayDuration={300}>
          <TooltipPrimitive.Trigger asChild>{children}</TooltipPrimitive.Trigger>
          <TooltipPrimitive.Portal>
            <TooltipPrimitive.Content className="loom-Tooltip__Content" collisionPadding={8} side="top" sideOffset={6}>
              {content}
            </TooltipPrimitive.Content>
          </TooltipPrimitive.Portal>
        </TooltipPrimitive.Root>
      </TooltipPrimitive.Provider>
    </TooltipTriggerContext.Provider>
  )
}
