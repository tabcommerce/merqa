import { createContext, useContext } from 'react'

import type { Account, AccountApi } from './api'
import type { Config } from './config'
import type { T } from './strings'

export type AppContext = {
  config: Config
  t: T
  api: AccountApi
  account: Account
  setAccount: (a: Account) => void
  /** navigate goes to an account address without reloading the page. */
  navigate: (to: string, opts?: { replace?: boolean }) => void
  location: { pathname: string; search: string }
}

export const Ctx = createContext<AppContext | null>(null)

export function useApp(): AppContext {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('outside the account app')
  return ctx
}
