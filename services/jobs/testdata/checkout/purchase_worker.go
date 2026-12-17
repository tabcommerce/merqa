package checkout

import "tabcommerce.io/jobs/internal/modules/replenishment"

// These aliases let the native checkout integration tests run the jobs
// worker with a local mail sink and the same renewal callback as production.
type RenewalWorker = replenishment.Worker
type RenewalNotice = replenishment.Notice
