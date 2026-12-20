// The store's policies and privacy notice (server markup, .merqa-co-footer) always close the main
// column: the page moves them there. While it loads, the server skeleton draws their shape there
// and checkout.css hides the server copy, so it never sits across the column split.
const footer = globalThis.document?.querySelector('.merqa-co-footer')

// Into the slot, and back to the page before that view goes, for the next one to take.
const place = (slot: Element | null) => { if (footer) (slot || document.body).append(footer) }

export const FooterSlot = () => <div ref={place} class="merqa-co-footer-slot" />
