import { Card, Layout, Skeleton, SkeletonDisplayText, SkeletonText } from '@project-w/storefront-ui'
import type { ReactNode } from 'react'

// Loading states shaped like the pages they stand for, so content lands
// where the placeholder was. The app shows them before the account state
// answers too, picked by the address, so the first load keeps one shape.

/** The order cards: what was bought, then where the order stands over its number, day and total, beside its action. */
export function OrdersSkeleton() {
  return (
    <ul className="merqa-ac-orders" aria-hidden="true">
      {[0, 1, 2].map((i) => (
        <li key={i} className="merqa-ac-order-card merqa-ac-order-card--skeleton">
          <div className="merqa-ac-order-card__item">
            <Skeleton width={64} height={64} borderRadius="200" />
            <div className="merqa-ac-skeleton merqa-ac-skeleton--field"><Skeleton width="60%" height={14} /><Skeleton width={48} height={12} /></div>
          </div>
          <div className="merqa-ac-order-card__body">
            <div className="merqa-ac-order-card__head"><Skeleton width={136} height={22} /><Skeleton width={176} height={16} /></div>
            <div className="merqa-ac-order-card__action"><Skeleton width={88} height={34} borderRadius="200" /></div>
          </div>
        </li>
      ))}
    </ul>
  )
}

/** DownloadsSkeleton is two files, each with its button. */
export function DownloadsSkeleton() {
  return (
    <ul className="merqa-ac-downloads" aria-hidden="true">
      {[0, 1].map((i) => (
        <li key={i} className="merqa-ac-download">
          <div className="merqa-ac-skeleton merqa-ac-skeleton--field"><Skeleton width="60%" height={14} /><Skeleton width="40%" height={12} /></div>
          <Skeleton width={96} height={32} borderRadius="200" />
        </li>
      ))}
    </ul>
  )
}

/** WishlistSkeleton is the product grid: photo, name, price, action. */
export function WishlistSkeleton() {
  return (
    <ul className="merqa-ac-products" aria-hidden="true">
      {[0, 1, 2, 3].map((i) => (
        <li key={i} className="merqa-ac-product merqa-ac-product--skeleton">
          <div className="merqa-ac-product__media" />
          <div className="merqa-ac-product__body"><Skeleton width="75%" height={14} /><Skeleton width="40%" height={14} /></div>
          <div className="merqa-ac-product__action"><Skeleton width={96} height={16} /></div>
        </li>
      ))}
    </ul>
  )
}

/** AddressesSkeleton is the two address rows. */
export function AddressesSkeleton() {
  return (
    <div className="merqa-ac-rows" aria-hidden="true">
      {[0, 1].map((i) => (
        <div key={i} className="merqa-ac-row"><div className="merqa-ac-skeleton merqa-ac-skeleton--field"><Skeleton width={112} height={12} /><SkeletonText lines={3} /></div></div>
      ))}
    </div>
  )
}

/** ProfileSkeleton is the profile page: name and email, then addresses (custom fields, when a store has them, arrive with the page). */
export function ProfileSkeleton() {
  return (
    <div className="merqa-ac-stack merqa-ac-stack--narrow" aria-hidden="true">
      <SkeletonDisplayText maxWidth="7ch" />
      <Card>
        <div className="merqa-ac-details">
          {[0, 1].map((i) => <div key={i} className="merqa-ac-skeleton merqa-ac-skeleton--field"><Skeleton width={64} height={12} /><Skeleton width="70%" height={14} /></div>)}
        </div>
      </Card>
      <Card><div className="merqa-ac-skeleton"><Skeleton width={88} height={16} /><AddressesSkeleton /></div></Card>
    </div>
  )
}

/** AuthSkeleton stands in for the centered sign-in card while account state loads. */
export function AuthSkeleton() {
  return (
    <div className="merqa-ac-auth loom-AuthPage" aria-hidden="true">
      <div className="loom-AuthPage__Column merqa-ac-skeleton">
        <Skeleton width={112} height={24} />
        <div className="merqa-ac-skeleton">
          <SkeletonDisplayText maxWidth="8ch" />
          <SkeletonText lines={1} />
        </div>
        <div className="merqa-ac-skeleton">
          <Skeleton width="100%" height={44} borderRadius="200" />
          <Skeleton width="100%" height={44} borderRadius="200" />
        </div>
      </div>
    </div>
  )
}

/** PageSkeleton is the page for an address while the account state loads. */
export function PageSkeleton({ page }: { page: 'auth' | 'orders' | 'order' | 'profile' | 'wishlist' | 'downloads' | 'other' }) {
  if (page === 'auth') return <AuthSkeleton />
  if (page === 'order') return <OrderSkeleton up={<Skeleton width={20} height={20} />} />
  if (page === 'profile') return <ProfileSkeleton />
  if (page === 'wishlist') {
    return (
      <div className="merqa-ac-stack" aria-hidden="true">
        <SkeletonDisplayText maxWidth="7ch" />
        <WishlistSkeleton />
      </div>
    )
  }
  if (page === 'downloads') {
    return (
      <div className="merqa-ac-stack merqa-ac-stack--narrow" aria-hidden="true">
        <SkeletonDisplayText maxWidth="8ch" />
        <Card><DownloadsSkeleton /></Card>
      </div>
    )
  }
  if (page === 'orders') {
    return (
      <div className="merqa-ac-stack" aria-hidden="true">
        <SkeletonDisplayText maxWidth="6ch" />
        <OrdersSkeleton />
      </div>
    )
  }
  return (
    <div className="merqa-ac-stack" aria-hidden="true">
      <SkeletonDisplayText maxWidth="12ch" />
      <Card><div className="merqa-ac-skeleton"><SkeletonText lines={4} /></div></Card>
    </div>
  )
}

/** OrderSkeleton is the order page's shape while it loads: header, status, items, summary and details. */
export function OrderSkeleton({ up }: { up: ReactNode }) {
  return (
    <div className="merqa-ac-stack" aria-hidden="true">
      <header className="merqa-ac-order-head merqa-ac-order-head--quiet">
        <div className="merqa-ac-head">
          {up}
          <div className="merqa-ac-head__text">
            <SkeletonDisplayText maxWidth="9ch" />
            <Skeleton width={200} height={14} />
          </div>
        </div>
        <div className="merqa-ac-order-head__actions"><Skeleton width={112} height={32} borderRadius="200" /></div>
      </header>
      <Layout>
        <Layout.Section>
          <div className="merqa-ac-stack merqa-ac-stack--tight">
            <Card>
              <div className="merqa-ac-status">
                <Skeleton width={160} height={22} />
                <div className="merqa-ac-steps">
                  {[0, 1, 2, 3].map((i) => (
                    <div key={i} className="merqa-ac-skeleton-step"><Skeleton width="100%" height={4} borderRadius="full" /><Skeleton width="60%" height={14} /></div>
                  ))}
                </div>
              </div>
            </Card>
            <Card>
              <div className="merqa-ac-skeleton">
                <Skeleton width={64} height={16} />
                <div className="merqa-ac-lines">
                  {[0, 1, 2].map((i) => (
                    <div key={i} className="merqa-ac-lines__row">
                      <Skeleton width={56} height={56} borderRadius="200" />
                      <SkeletonText lines={2} />
                      <Skeleton width={64} height={14} />
                    </div>
                  ))}
                </div>
                <SkeletonText lines={3} />
              </div>
            </Card>
          </div>
        </Layout.Section>
        <Layout.Section variant="oneThird">
          <Card>
            <div className="merqa-ac-skeleton">
              <Skeleton width={104} height={16} />
              {[0, 1, 2].map((i) => <div key={i} className="merqa-ac-skeleton"><Skeleton width="45%" height={12} /><SkeletonText lines={2} /></div>)}
            </div>
          </Card>
        </Layout.Section>
      </Layout>
    </div>
  )
}
