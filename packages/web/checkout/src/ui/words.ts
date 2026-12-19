// The choice sheet's two words. The theme ships a Search of its own (checkout.pickup_search) and no Close, so Close is
// here in the default theme's languages; a theme's checkout.close overrides it, and other languages read English.
import type { T } from '../strings'

const CLOSE: Record<string, string> = {
  en: 'Close', ar: 'إغلاق', cs: 'Zavřít', da: 'Luk', de: 'Schließen', es: 'Cerrar', fi: 'Sulje', fr: 'Fermer', it: 'Chiudi', ja: '閉じる',
  nb: 'Lukk', nl: 'Sluiten', pl: 'Zamknij', pt: 'Fechar', sv: 'Stäng', zh: '关闭',
}
const own = (t: T, key: string) => { const text = t(key); return text === key ? '' : text }

export const closeWord = (t: T, locale: string) => own(t, 'close') || CLOSE[locale.toLowerCase().split(/[-_]/)[0]!] || CLOSE.en!
export const searchWord = (t: T) => own(t, 'pickup_search') || 'Search'
