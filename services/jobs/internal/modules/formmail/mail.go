// Package formmail delivers one notification attempt for each merchant form submission.
package formmail

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/modules/notifications"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
)

type Args struct {
	SubmissionID int64 `json:"submission_id"`
}

func (Args) Kind() string { return "formmail" }

type Worker struct {
	river.WorkerDefaults[Args]
	DB     *pgxpool.Pool
	Key    *sealedbox.PrivateKey
	Sender interface {
		Send(context.Context, email.Config, email.Message) (email.Result, error)
	}
}

func (w *Worker) Work(ctx context.Context, job *river.Job[Args]) error {
	q := sqlc.New(w.DB)
	cfg, err := notifications.Provider(ctx, q, w.Key, uuid.Nil)
	if err != nil {
		return err
	}
	return w.deliver(ctx, q, job.Args.SubmissionID, cfg)
}
func (w *Worker) deliver(ctx context.Context, q *sqlc.Queries, id int64, cfg email.Config) error {
	r, err := q.ClaimFormMail(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	state := "skipped"
	// Mail to the store's own team: only a permanent bounce removes a recipient (notifications.md "Bounces and complaints").
	var to []string
	for _, address := range r.NotifyEmails {
		reason, err := domain.Suppressed(ctx, w.DB, address, true)
		if err != nil {
			return err
		}
		if reason == "" {
			to = append(to, address)
		}
	}
	if len(to) > 0 && cfg.Provider != "" {
		m := email.Message{Transactional: true, Key: fmt.Sprintf("form-submission-%d", id), To: to, From: cfg.From, Subject: "New form submission", Text: fmt.Sprintf("Form submission %d is available in your store admin.", id)}
		result, err := w.Sender.Send(ctx, cfg, m)
		// The committed claim also covers a crash or unknown result after transmission.
		if err != nil || result.Status != "accepted" {
			return errors.New("form notification delivery unconfirmed")
		}
		state = "sent"
	}
	return q.FinishFormMail(ctx, sqlc.FinishFormMailParams{ID: id, MailState: state})
}
