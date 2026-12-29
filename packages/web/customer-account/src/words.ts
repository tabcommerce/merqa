// The platform's own words in every language it speaks, one list per language: build.mjs packs this module, and words of
// one language compress best side by side.
import account from './account-words.json' with { type: 'json' }
import company from './company-words.json' with { type: 'json' }
import deposit from '../../deposit-words.json' with { type: 'json' }

const words: Record<string, Record<string, string>> = {}
for (const lang of Object.keys(deposit) as (keyof typeof deposit)[]) words[lang] = { ...deposit[lang], ...company[lang], ...account[lang] }
export default words
