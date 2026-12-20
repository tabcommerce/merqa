// The store's policies and privacy notice (server markup, .merqa-co-footer) always close the main
// column: the page moves them there. While it loads, the server skeleton draws their shape there
// and checkout.css hides the server copy, so it never sits across the column split.
const footer = globalThis.document?.querySelector('.merqa-co-footer')

// Its one button opens the policies (checkout.html) as a modal, on pages without a slot too (cart recovery).
// Choosing, closing and the focus are the browser's and checkout.css's.
footer?.querySelector('button')?.addEventListener('click', () => document.querySelector<HTMLDialogElement>('#merqa-policies')!.showModal())

// Into the slot, and back to the page before that view goes, for the next one to take.
const place = (slot: Element | null) => { if (footer) (slot || document.body).append(footer) }

export const FooterSlot = () => <div ref={place} class="merqa-co-footer-slot" />
