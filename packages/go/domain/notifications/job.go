package notifications

import "github.com/google/uuid"

// JobArgs carries references only. The worker resolves recipients and content from the store database.
type JobArgs struct {
	StoreID uuid.UUID `json:"store_id"`
	EventID uuid.UUID `json:"event_id"`
}

func (JobArgs) Kind() string { return "notification_email" }
