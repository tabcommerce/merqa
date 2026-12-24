package support

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "tabcommerce.io/domain/support/internal/supportdb"
	"tabcommerce.io/platform/supportfiles"
)

func (s *Service) files(ctx context.Context) (*supportfiles.Store, error) {
	id, err := db.New(s.db).Identity(ctx)
	if err != nil {
		return nil, err
	}
	return supportfiles.Open(s.dir, id)
}

func (s *Service) upload(ctx context.Context, c Command) (pgtype.UUID, error) {
	var zero pgtype.UUID
	data, mime, err := supportfiles.Prepare(c.Name, c.Data)
	if err != nil {
		return zero, ErrInvalid
	}
	store, err := s.files(ctx)
	if err != nil {
		return zero, err
	}
	// One committed charge per attempted object write across all replicas.
	// Never keep a transaction or a lock open across storage I/O.
	if err = s.charge(ctx, int64(max(len(c.Data), len(data)))); err != nil {
		return zero, err
	}
	id := uuid.New()
	sum := sha256.Sum256(data)
	err = db.New(s.db).Reserve(ctx, db.ReserveParams{Sha256: sum[:], ID: id, Mime: mime, SizeBytes: int32(len(data))})
	if err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err = store.Put(ctx, id, data); err != nil {
		return zero, err
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}

func (s *Service) Download(ctx context.Context, token string, id uuid.UUID) (File, error) {
	hash, err := visitor(token)
	if err != nil {
		return File{}, err
	}
	conv, err := db.New(s.db).Visitor(ctx, hash)
	if err != nil {
		return File{}, lookupError(err)
	}
	return s.File(ctx, conv.ID, id)
}
func (s *Service) File(ctx context.Context, conversation, id uuid.UUID) (File, error) {
	receipt, err := db.New(s.db).Download(ctx, db.DownloadParams{ConversationID: conversation, ID: id})
	if err != nil {
		return File{}, lookupError(err)
	}
	store, err := s.files(ctx)
	if err != nil {
		return File{}, err
	}
	data, err := store.Get(ctx, id)
	if err != nil {
		return File{}, err
	}
	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], receipt.Sha256) {
		return File{}, errors.New("invalid support file digest")
	}
	return File{Mime: receipt.Mime, Data: data}, nil
}

// Cleanup processes a bounded batch. Deletion is idempotent even across a
// crash between removing the object and acknowledging it in PostgreSQL.
func (s *Service) Cleanup(ctx context.Context) error {
	q := db.New(s.db)
	if err := q.PruneMessages(ctx); err != nil {
		return err
	}
	if err := q.PruneConversations(ctx); err != nil {
		return err
	}
	if err := q.TrimUsage(ctx); err != nil {
		return err
	}
	if err := q.SampleUsage(ctx); err != nil {
		return err
	}
	ids, err := q.ClaimFiles(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}
	store, err := s.files(ctx)
	if err != nil {
		return err
	}
	done := make([]uuid.UUID, 0, len(ids))
	var failures error
	for _, id := range ids {
		if err := store.Delete(ctx, id); err != nil {
			failures = errors.Join(failures, err)
		} else {
			done = append(done, id)
		}
	}
	return errors.Join(failures, q.ForgetFiles(ctx, done))
}

// Avoid repeating object writes after a lost response. This preflight never
// authorizes a write. The locked transaction repeats both checks after upload.
func (s *Service) checkUpload(ctx context.Context, id uuid.UUID, hash []byte, a Actor, c Command, digest []byte) (Thread, bool, error) {
	q := db.New(s.db)
	var row db.CommerceSupportConversation
	var err error
	guest := a.Kind == "guest"
	if guest {
		row, err = q.Visitor(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return Thread{}, false, nil
		}
		a.ID = row.ID
	} else {
		row, err = q.Conversation(ctx, id)
	}
	if err != nil {
		return Thread{}, false, lookupError(err)
	}
	prior, err := q.Previous(ctx, db.PreviousParams{ConversationID: row.ID, ActorKind: a.Kind, ActorID: a.ID, ClientKey: c.IdempotencyKey})
	if errors.Is(err, pgx.ErrNoRows) {
		_, err = transition(row, a, c)
		return Thread{}, false, err
	}
	if err != nil {
		return Thread{}, false, err
	}
	if !bytes.Equal(prior.Digest, digest) {
		return Thread{}, false, ErrConflict
	}
	res, err := history(ctx, q, row, prior.Seq-1, guest)
	return res, true, err
}
