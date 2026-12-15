import './styles.css'

import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'

import { App } from './App'
import { configFrom, readConfig, type Config } from './config'
import { ACCOUNT_SHELL, startLiveRefresh } from './preview-refresh'

/** The page, holding its config: an editor preview takes new config in place after each change. */
function Root({ initial }: { initial: Config }) {
  const [config, setConfig] = useState(initial)
  useEffect(() => {
    // The editor bridge selects, navigates, says `ready` and asks for refreshes (architecture §4.4).
    if (initial.preview) startLiveRefresh<Partial<Config>>(ACCOUNT_SHELL, (next) => setConfig({ ...configFrom(next), editor: initial.editor }))
  }, [initial])
  return <App config={config} />
}

const root = document.getElementById('merqa-account')
if (root) {
  createRoot(root).render(<Root initial={readConfig(root)} />)
}
