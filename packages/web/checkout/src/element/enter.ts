/** Enter in a test card field: inside a theme's form it would send that form, so the element pays instead, as on the platform page. */
export const paysOnEnter = (event: { key: string; target: unknown }) =>
  event.key === 'Enter' && String((event.target as { id?: string } | null)?.id || '').startsWith('merqa-test-')
