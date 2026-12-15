import { useId, type ComponentProps, type ReactNode } from 'react'

import { cn } from './cn'

export type InputProps = Pick<ComponentProps<'input'>, 'autoComplete' | 'autoFocus' | 'maxLength' | 'placeholder' | 'required'> & {
  label: ReactNode
  value: string
  onChange: (value: string) => void
  error?: ReactNode
  helpText?: ReactNode
  /** A text area this many rows tall. */
  multiline?: number
  type?: 'text' | 'email' | 'tel'
}

/** A labelled text field with its help and its error. */
export function Input({ error, helpText, label, multiline, onChange, type = 'text', ...props }: InputProps) {
  const id = useId()
  const shared = {
    ...props,
    'aria-describedby': [helpText ? `${id}-help` : '', error ? `${id}-error` : ''].filter(Boolean).join(' ') || undefined,
    'aria-invalid': error ? true : undefined,
    'aria-required': props.required || undefined,
    className: 'loom-Input__Input',
    id,
    onChange: (event: { currentTarget: { value: string } }) => onChange(event.currentTarget.value),
  }
  return (
    <div className="loom-InputField">
      <label className="loom-Input__Label" htmlFor={id}>{label}</label>
      <div className={cn('loom-Input', Boolean(multiline) && 'loom-Input--multiline', Boolean(error) && 'loom-Input--error')}>
        {multiline ? <textarea {...shared} rows={multiline} /> : <input {...shared} type={type} />}
        <div className="loom-Input__Backdrop" />
      </div>
      {helpText ? <div className="loom-Input__HelpText" id={`${id}-help`}>{helpText}</div> : null}
      {error ? <div className="loom-Input__Error" id={`${id}-error`}>{error}</div> : null}
    </div>
  )
}
