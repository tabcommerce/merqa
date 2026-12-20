// Terms and policies (checkout.html): the footer's button opens the modal, on every page that has one. Choosing a policy,
// closing and giving the focus back are the browser's and checkout.css's. A short policy's text is in the page; a long one
// is fetched when it is first shown, from the address the server wrote (data-src), and keeps its plain link until then.
import type { T } from '../strings'

export function policies(t: T) {
  const dialog = document.querySelector<HTMLDialogElement>('#merqa-policies')
  if (!dialog) return
  const select = dialog.querySelector('select')!

  async function show() {
    const section = dialog!.querySelectorAll('section')[select.selectedIndex]
    const src = section?.dataset.src
    if (!section || !src) return
    // Taken away while its request is out: coming back to the policy does not ask twice.
    delete section.dataset.src
    section.querySelector('[role]')?.remove()
    const line = (role: string, text: string) => {
      const p = document.createElement('p')
      p.setAttribute('role', role)
      p.textContent = text
      return section.appendChild(p)
    }
    const status = line('status', t('policy_loading'))
    section.setAttribute('aria-busy', 'true')
    try {
      const answer = await fetch(src, { headers: { Accept: 'application/json' }, signal: AbortSignal.timeout?.(15000) })
      const { html } = answer.ok ? await answer.json() : {}
      if (!html) throw 0
      // The link goes: whoever was on it stays with the policy.
      if (section.contains(document.activeElement)) section.focus()
      // The server's own document, through its rich text allowlist.
      section.innerHTML = html
    } catch {
      section.dataset.src = src
      status.remove()
      const retry = document.createElement('button')
      retry.type = 'button'
      retry.className = 'merqa-co-link-button'
      retry.textContent = t('retry')
      retry.onclick = () => { section.focus(); void show() }
      line('alert', t('policy_failed') + ' ').append(retry)
    }
    section.removeAttribute('aria-busy')
  }

  select.addEventListener('change', show)
  document.querySelector('.merqa-co-footer button')?.addEventListener('click', () => { dialog.showModal(); void show() })
}
