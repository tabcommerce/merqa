// A company order's deposit and balance under a total, as the server split it (packages/web/deposits.ts). Paid to the
// store, or by card where the server offers it: this only says so, on the checkout and the thank-you page alike.
import type { ReviewRow } from '../model'
import type { T } from '../strings'

export function Deposit({ t, status, rows, note, money }: { t: T; status?: string; rows: ReviewRow[]; note?: string; money(amount: number): string }) {
  return (
    <div class="merqa-co-deposit">
      {status ? <p class="merqa-co-deposit__status">{status}</p> : null}
      {rows.length ? (
        <dl class="merqa-co-totals">
          {rows.map((r) => [
            <dt key={r.label + 't'}>{r.label}</dt>,
            <dd key={r.label + 'd'}>{r.amount === null ? <span class="merqa-co-totals__pending">{t('shipping_pending')}</span> : money(r.amount)}</dd>,
          ])}
        </dl>
      ) : null}
      {note ? <p class="merqa-co-hint">{note}</p> : null}
    </div>
  )
}
