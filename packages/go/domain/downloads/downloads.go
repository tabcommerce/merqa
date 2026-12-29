// Package downloads manages immutable private files and order line grants.
package downloads

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/downloads/internal/filedb"
)

const MaxBytes = 32 << 20

var ErrInvalid = errors.New("invalid digital file or assignment")
var ErrDenied = errors.New("download unavailable")

type DigitalFile struct {
	ID    string `json:"id" format:"uuid"`
	Name  string `json:"name" maxLength:"180"`
	Bytes int32  `json:"bytes"`
}

type DigitalOffer struct {
	VariantID       int64         `json:"variant_id" minimum:"0"`
	Files           []DigitalFile `json:"files" maxItems:"20"`
	Override        bool          `json:"override_files"`
	Max             int32         `json:"max_downloads" minimum:"0" maximum:"1000000"`
	Days            int32         `json:"lifetime_days" minimum:"0" maximum:"36500"`
	Multiple        bool          `json:"multiple"`
	Acknowledgement string        `json:"acknowledgement" maxLength:"500"`
}

type DigitalAssignment struct {
	Offers      []DigitalOffer `json:"offers" maxItems:"101"`
	Original    string         `json:"original,omitempty" format:"uuid"`
	Replacement string         `json:"replacement,omitempty" format:"uuid"`
}

type database interface {
	Begin(context.Context) (pgx.Tx, error)
}

func Upload(ctx context.Context, db filedb.DBTX, key uuid.UUID, name string, r io.ReaderAt, size int64) (DigitalFile, error) {
	if key == uuid.Nil || size <= 0 || size > MaxBytes || name == "" || utf8.RuneCountInString(name) > 180 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return DigitalFile{}, ErrInvalid
	}
	var head [5]byte
	if _, err := r.ReadAt(head[:], 0); err != nil {
		return DigitalFile{}, ErrInvalid
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip":
		z, err := zip.NewReader(r, size)
		if err != nil || len(z.File) == 0 || !bytes.HasPrefix(head[:], []byte("PK\x03\x04")) {
			return DigitalFile{}, ErrInvalid
		}
	case ".pdf":
		tail := make([]byte, min(size, 1024))
		if _, err := r.ReadAt(tail, size-int64(len(tail))); err != nil || string(head[:]) != "%PDF-" || !bytes.HasSuffix(bytes.TrimSpace(tail), []byte("%%EOF")) {
			return DigitalFile{}, ErrInvalid
		}
	default:
		return DigitalFile{}, ErrInvalid
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(r, 0, size)); err != nil {
		return DigitalFile{}, err
	}
	f := filedb.CreateFileParams{ID: key, Name: name, Bytes: int32(size), Digest: hex.EncodeToString(hash.Sum(nil))}
	q := filedb.New(db)
	if err := q.CreateFile(ctx, f); err != nil {
		return DigitalFile{}, err
	}
	existing, err := q.Existing(ctx, key)
	if err != nil {
		return DigitalFile{}, err
	}
	if existing.Name != name || existing.Digest != f.Digest || existing.Bytes != f.Bytes || existing.StorageState == "deleting" {
		return DigitalFile{}, ErrInvalid
	}
	if err = InstallObject(key, f.Digest, size, io.NewSectionReader(r, 0, size)); err != nil {
		return DigitalFile{}, err
	}
	n, err := q.CommitFile(ctx, filedb.CommitFileParams{ID: key, Digest: f.Digest})
	if err != nil {
		return DigitalFile{}, err
	}
	if n != 1 {
		return DigitalFile{}, ErrInvalid
	}
	return DigitalFile{key.String(), name, int32(size)}, nil
}

func ReadOffers(ctx context.Context, db database, product int64) ([]DigitalOffer, error) {
	var out []DigitalOffer
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		raw, err := filedb.New(tx).Offers(ctx, product)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &out)
	})
	return out, err
}

func Save(ctx context.Context, tx pgx.Tx, product int64, a *DigitalAssignment) error {
	if a == nil {
		return nil
	}
	seen := map[int64]bool{}
	for _, o := range a.Offers {
		if seen[o.VariantID] || o.VariantID < 0 || len(o.Files) > 20 || o.Max < 0 || o.Days < 0 || o.Days > 36500 {
			return ErrInvalid
		}
		seen[o.VariantID] = true
		ids := map[uuid.UUID]bool{}
		for _, f := range o.Files {
			id, err := uuid.Parse(f.ID)
			if err != nil || ids[id] {
				return ErrInvalid
			}
			ids[id] = true
		}
	}
	q := filedb.New(tx)
	if err := q.ClearOffers(ctx, product); err != nil {
		return err
	}
	if len(a.Offers) == 0 {
		return nil
	}
	raw, err := json.Marshal(a.Offers)
	if err != nil {
		return err
	}
	n, err := q.SaveOffers(ctx, filedb.SaveOffersParams{Product: product, Offers: raw})
	if err != nil {
		return err
	}
	if n != int64(len(a.Offers)) {
		return ErrInvalid
	}
	if a.Original != "" || a.Replacement != "" {
		old, e := uuid.Parse(a.Original)
		next, e2 := uuid.Parse(a.Replacement)
		if e != nil || e2 != nil || old == next {
			return ErrInvalid
		}
		return q.ReplaceHistory(ctx, filedb.ReplaceHistoryParams{Original: old, Replacement: next, Product: pgtype.Int8{Int64: product, Valid: true}})
	}
	return nil
}

func Incomplete(ctx context.Context, tx pgx.Tx, product int64) (bool, error) {
	return filedb.New(tx).Incomplete(ctx, product)
}

func Snapshot(ctx context.Context, tx pgx.Tx, order int64, accepted string) error {
	return filedb.New(tx).Snapshot(ctx, filedb.SnapshotParams{Purchase: order, AcceptedText: accepted})
}

type DigitalGrant struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Number   string `json:"number"`
	Bytes    int32  `json:"bytes"`
	Max      int32  `json:"max_downloads"`
	Used     int32  `json:"used"`
	Expires  string `json:"expires,omitempty"`
	Revision int64  `json:"revision"`
	Status   string `json:"status"`
}

type Scope struct {
	Purchase, Buyer int64
	Address         string
}

func List(ctx context.Context, db *pgxpool.Pool, scope Scope) ([]DigitalGrant, error) {
	rows, err := filedb.New(db).List(ctx, filedb.ListParams{Purchase: scope.Purchase, Buyer: scope.Buyer, Address: scope.Address})
	if err != nil {
		return nil, err
	}
	result := make([]DigitalGrant, 0, len(rows))
	for _, r := range rows {
		g := DigitalGrant{ID: r.ID.String(), Name: r.Name, Bytes: r.Bytes, Title: r.Title, Number: r.Number, Max: r.MaxDownloads, Used: r.Used, Revision: r.Revision}
		if r.Expires.Valid {
			g.Expires = r.Expires.Time.UTC().Format(time.RFC3339)
		}
		switch {
		case r.Revoked:
			g.Status = "revoked"
		case r.Available:
			g.Status = "ready"
		case r.PaymentStatus != "":
			g.Status = r.PaymentStatus
		case !r.Eligible:
			g.Status = "unavailable"
		case r.MaxDownloads > 0 && r.Used >= r.MaxDownloads:
			g.Status = "exhausted"
		default:
			g.Status = "expired"
		}
		result = append(result, g)
	}
	return result, nil
}

func reserve(ctx context.Context, db database, p filedb.ReserveParams) (filedb.ReserveRow, error) {
	var r filedb.ReserveRow
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := filedb.New(tx)
		if _, err := q.LockGrant(ctx, p.GrantID); err != nil {
			return err
		}
		if err := q.ReleaseFailedKey(ctx, filedb.ReleaseFailedKeyParams{Attempt: p.Attempt, GrantID: p.GrantID}); err != nil {
			return err
		}
		var err error
		r, err = q.Reserve(ctx, p)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrDenied
	}
	return r, err
}

type Transfer struct {
	Name   string
	Size   int32
	body   io.ReadCloser
	finish func(int64, bool) error
}

func (t *Transfer) WriteTo(w io.Writer) (int64, error) {
	defer t.body.Close()
	n, err := io.CopyN(w, t.body, int64(t.Size))
	return n, errors.Join(err, t.finish(n, err == nil && n == int64(t.Size)))
}

// Open is called only after the storefront has verified ownership of the grant.
// Release the grant lock before fetching or sending file content.
func Open(ctx context.Context, db *pgxpool.Pool, id, attempt uuid.UUID, ip, agent string) (*Transfer, error) {
	if attempt == uuid.Nil || id == uuid.Nil {
		return nil, ErrDenied
	}
	r, err := reserve(ctx, db, filedb.ReserveParams{GrantID: id, Attempt: attempt, Peer: ip, Agent: strings.ToValidUTF8(agent[:min(512, len(agent))], "")})
	if err != nil {
		return nil, err
	}
	q := filedb.New(db)
	finish := func(n int64, ok bool) error {
		if r.Retry {
			return nil
		}
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return q.Finish(end, filedb.FinishParams{Attempt: attempt, N: int32(n), Complete: ok})
	}
	body, err := OpenObject(r.FileID, r.Digest, int64(r.Bytes))
	if err != nil {
		return nil, errors.Join(ErrInvalid, err, finish(0, false))
	}
	return &Transfer{Name: r.Name, Size: r.Bytes, body: body, finish: finish}, nil
}

type DigitalEvent struct {
	DigitalGrant string `json:"grant"`
	Name         string `json:"name"`
	FileID       string `json:"file_id"`
	Kind         string `json:"kind"`
	At           string `json:"at"`
	IP           string `json:"ip"`
	Agent        string `json:"agent"`
	Bytes        int32  `json:"bytes"`
}

type DigitalReport struct {
	Next   string         `json:"next,omitempty"`
	Files  []DigitalGrant `json:"files"`
	Events []DigitalEvent `json:"events"`
}

func Inspect(ctx context.Context, db *pgxpool.Pool, id int64, cursor uuid.UUID) (DigitalReport, error) {
	files, err := List(ctx, db, Scope{Purchase: id})
	if err != nil {
		return DigitalReport{}, err
	}
	report := DigitalReport{Files: files, Events: []DigitalEvent{}}
	if len(files) == 0 {
		return report, nil
	}
	events, err := filedb.New(db).History(ctx, filedb.HistoryParams{Purchase: id, CursorID: cursor})
	if len(events) > 100 {
		events = events[:100]
		report.Next = events[99].ID.String()
	}
	for _, e := range events {
		report.Events = append(report.Events, DigitalEvent{e.GrantID.String(), e.Name, e.FileID.String(), e.Kind, e.OccurredAt.Time.UTC().Format(time.RFC3339), e.Ip, e.Agent, e.Transferred})
	}
	return report, err
}

func Change(ctx context.Context, tx pgx.Tx, purchase int64, grant uuid.UUID, revision int64, action string) error {
	if action != "reset" && action != "revoke" && action != "extend" {
		return ErrInvalid
	}
	n, err := filedb.New(tx).Manage(ctx, filedb.ManageParams{Purchase: purchase, GrantID: grant, Revision: revision, Action: action})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrDenied
	}
	return nil
}

func CanResend(ctx context.Context, tx pgx.Tx, id int64, grant uuid.UUID) error {
	ok, err := filedb.New(tx).CanResend(ctx, filedb.CanResendParams{ID: grant, OrderID: id})
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

func HasPurchases(ctx context.Context, db *pgxpool.Pool, customer int64) (bool, error) {
	if customer == 0 {
		enabled, err := filedb.New(db).OffersDownloads(ctx)
		return enabled.Bool, err
	}
	return filedb.New(db).HasPurchases(ctx, filedb.HasPurchasesParams{Buyer: customer})
}
