import type { ReactNode } from 'react'

export type CheckboxProps = {
  label: ReactNode
  checked: boolean
  onChange: (checked: boolean) => void
}

/** The whole label toggles the control. A disabled fieldset disables it with the rest of the form. */
export function Checkbox({ label, checked, onChange }: CheckboxProps) {
  return (
    <label className="loom-Checkbox">
      <input className="loom-Checkbox__Input" type="checkbox" checked={checked} onChange={(event) => onChange(event.currentTarget.checked)} />
      <span>{label}</span>
    </label>
  )
}
