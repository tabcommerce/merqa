import { Card } from '@project-w/storefront-ui'

import { addressLines, isEmpty } from '../address'
import type { Address, CompanyLocation, Country } from '../api'
import { useApp } from '../context'

/**
 * Where the customer may order for a company, and on what terms. Read only: the location of an order is chosen in the
 * cart or at checkout, and this card says so.
 */
export function Companies({ locations, countries }: { locations: CompanyLocation[]; countries: Country[] }) {
  const { config, t } = useApp()
  const percent = (n: number) => new Intl.NumberFormat(config.locale.replace(/_/g, '-') || 'en', { style: 'percent', maximumFractionDigits: 2 }).format(n / 100)
  const address = (label: string, a: Address) => (
    <div className="merqa-ac-details__item">
      <dt>{label}</dt>
      <dd>{addressLines(a, countries).map((line, i) => <span key={i}>{line}</span>)}</dd>
    </div>
  )
  return (
    <Card title={t('company_locations')}>
      <p className="merqa-ac-meta merqa-ac-company__help">{t('company_locations_help')}</p>
      <ul className="merqa-ac-rows">
        {locations.map((l) => {
          const saved = !isEmpty(l.address)
          const terms = [
            l.terms > 0 && t('company_terms', { days: l.terms }),
            l.deposit_percent && t('company_deposit', { percent: percent(l.deposit_percent) }),
            l.review && t('company_needs_review'),
          ].filter(Boolean).join(' · ')
          const billed = l.billing_address && !isEmpty(l.billing_address)
          return (
            <li key={l.id} className="merqa-ac-row merqa-ac-company">
              <h3 className="merqa-ac-company__name">{l.company} · {l.name}</h3>
              <p>{t(l.role === 'admin' ? 'company_role_admin' : 'company_role_ordering')}</p>
              {terms ? <p>{terms}</p> : null}
              {saved || billed ? (
                <dl className="merqa-ac-details">
                  {saved ? address(t('addresses.shipping'), l.address) : null}
                  {billed ? address(t('addresses.billing'), l.billing_address!) : null}
                </dl>
              ) : null}
              {!saved || l.flexible ? <p className="merqa-ac-meta">{t(saved ? 'company_other_address' : 'company_no_address')}</p> : null}
            </li>
          )
        })}
      </ul>
    </Card>
  )
}
