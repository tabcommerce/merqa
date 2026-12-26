package downloads

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/downloads/internal/filedb"
)

const MaxAttachmentBytes = 10 << 20

var ErrConflict = errors.New("attachment changed or request key reused")

// Attachment is a single immutable revision. Only the merchant gets history and audit fields.
type Attachment struct {
	ID        uuid.UUID `json:"id"`
	Revision  int64     `json:"revision"`
	Version   int64     `json:"version"`
	Name      string    `json:"name"`
	Mime      string    `json:"mime"`
	Bytes     int32     `json:"bytes"`
	LineTitle string    `json:"line_title"`
	Line      int64     `json:"line_id,omitempty"`
	Filename  string    `json:"filename,omitempty"`
	Visible   bool      `json:"visible,omitempty"`
	Actor     string    `json:"actor,omitempty"`
	Created   string    `json:"created_at,omitempty"`
	Action    string    `json:"action,omitempty"`
}

type AttachmentChange struct {
	ID, Key                uuid.UUID
	Expected, Line         int64
	Name, Filename, Action string
	Visible                bool
	Body                   []byte `json:"-"`
}

func attachmentName(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 180 && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

// ValidArtwork applies the same filename, document and raster checks as order attachments.
func ValidArtwork(name string, b []byte) bool { return attachmentType(name, b) != "" }

func attachmentType(name string, b []byte) string {
	if !attachmentName(name) || len(b) == 0 || len(b) > MaxAttachmentBytes {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".pdf" && bytes.HasPrefix(b, []byte("%PDF-")) && bytes.HasSuffix(bytes.TrimSpace(b), []byte("%%EOF")) {
		return "application/pdf"
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width <= 0 || c.Height <= 0 || c.Width > 16000000/c.Height {
		return ""
	}
	if !(format == "jpeg" && (ext == ".jpg" || ext == ".jpeg") || format == "png" && ext == ".png") {
		return ""
	}
	if _, _, err = image.Decode(bytes.NewReader(b)); err != nil {
		return ""
	}
	return "image/" + format
}

func attachment(r filedb.CommerceOrderAttachment) Attachment {
	return Attachment{ID: r.ID, Revision: r.Revision, Version: r.Version, Name: r.Name, Filename: r.Filename, Mime: r.Mime, Bytes: r.Bytes, Line: r.LineID, LineTitle: r.LineTitle, Visible: r.Visible, Actor: r.Actor, Created: r.CreatedAt.Time.UTC().Format(time.RFC3339Nano), Action: r.Action}
}
func shared(r filedb.CommerceSharedAttachment) Attachment {
	file := Attachment{ID: r.ID, Revision: r.Revision, Version: r.Version, Name: r.Name, Mime: r.Mime, Bytes: r.Bytes, LineTitle: r.LineTitle}
	file.Name = file.DownloadName()
	return file
}

func Attachments(ctx context.Context, db *pgxpool.Pool, order int64, buyer bool) ([]Attachment, error) {
	q := filedb.New(db)
	out := []Attachment{}
	if buyer {
		rows, e := q.SharedAttachments(ctx, order)
		for _, r := range rows {
			out = append(out, shared(r))
		}
		return out, e
	}
	rows, e := q.AttachmentHistory(ctx, order)
	for _, r := range rows {
		out = append(out, attachment(r))
	}
	return out, e
}

func missingAttachment(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDenied
	}
	return err
}

func sumHex(b []byte) string { hash := sha256.Sum256(b); return hex.EncodeToString(hash[:]) }

// SaveAttachment serializes writers for one order. The object is made durable
// before commit, so neither an interrupted upload nor a failed edit is published.
func SaveAttachment(ctx context.Context, db *pgxpool.Pool, order int64, actor string, m AttachmentChange) (Attachment, error) {
	var result Attachment
	if m.Key == uuid.Nil || actor == "" || m.Line < 0 || order <= 0 {
		return result, ErrInvalid
	}
	mime := ""
	if m.Action == "upload" {
		mime = attachmentType(m.Filename, m.Body)
		if mime == "" {
			return result, ErrInvalid
		}
	} else if m.ID == uuid.Nil || len(m.Body) != 0 || !(m.Action == "remove" || m.Action == "edit" && attachmentName(m.Name)) {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return result, err
	}
	digest := sumHex(m.Body)
	fingerprint := sumHex(append(raw, digest...))
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := filedb.New(tx)
		if _, e := q.LockAttachmentOrder(ctx, order); e != nil {
			return missingAttachment(e)
		}
		replay, e := q.AttachmentReplay(ctx, m.Key)
		if e == nil {
			if replay.OrderID != order || replay.Fingerprint != fingerprint || replay.Actor != actor {
				return ErrConflict
			}
			result = attachment(replay)
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		p := filedb.AppendAttachmentParams{ID: m.ID, OrderID: order, Revision: m.Expected + 1, Action: m.Action, Actor: actor, RequestID: m.Key, Fingerprint: fingerprint}
		if m.ID == uuid.Nil {
			if m.Expected != 0 {
				return ErrInvalid
			}
			p.ID = uuid.New()
			p.Name = m.Filename
			p.LineID = m.Line
			if m.Line > 0 {
				p.LineTitle, e = q.AttachmentLine(ctx, filedb.AttachmentLineParams{OrderID: order, ID: m.Line})
				if e != nil {
					return missingAttachment(e)
				}
			}
		} else {
			prev, e := q.AttachmentCurrent(ctx, filedb.AttachmentCurrentParams{OrderID: order, ID: m.ID})
			if e != nil {
				return missingAttachment(e)
			}
			if prev.Action == "remove" || prev.Revision != m.Expected || m.Line != 0 && m.Line != prev.LineID {
				return ErrConflict
			}
			p.LineID, p.LineTitle, p.Version, p.Name = prev.LineID, prev.LineTitle, prev.Version, prev.Name
			p.Filename, p.Mime, p.Bytes, p.ObjectID, p.Digest = prev.Filename, prev.Mime, prev.Bytes, prev.ObjectID, prev.Digest
		}
		switch m.Action {
		case "upload":
			p.Version++
			p.ObjectID = uuid.New()
			p.Filename, p.Mime, p.Bytes, p.Digest = m.Filename, mime, int32(len(m.Body)), digest
			if m.Name != "" {
				if !attachmentName(m.Name) {
					return ErrInvalid
				}
				p.Name = m.Name
			}
		case "edit":
			p.Name, p.Visible = strings.TrimSpace(m.Name), m.Visible
		}
		row, e := q.AppendAttachment(ctx, p)
		if e != nil {
			return e
		}
		if m.Action == "upload" {
			if e = InstallObject(p.ObjectID, digest, int64(p.Bytes), bytes.NewReader(m.Body)); e != nil {
				return e
			}
		}
		result = attachment(row)
		return nil
	})
	return result, err
}

func ReadAttachment(ctx context.Context, db *pgxpool.Pool, order int64, id uuid.UUID, revision int64, buyer bool) (Attachment, io.ReadCloser, error) {
	var info Attachment
	var object uuid.UUID
	var digest string
	q := filedb.New(db)
	if buyer {
		row, e := q.SharedAttachment(ctx, filedb.SharedAttachmentParams{OrderID: order, ID: id, Revision: revision})
		if e != nil {
			return info, nil, missingAttachment(e)
		}
		info, object, digest = shared(row), row.ObjectID, row.Digest
	} else {
		row, e := q.AttachmentRevision(ctx, filedb.AttachmentRevisionParams{OrderID: order, ID: id, Revision: revision})
		if e != nil {
			return info, nil, missingAttachment(e)
		}
		info, object, digest = attachment(row), row.ObjectID, row.Digest
	}
	f, e := OpenObject(object, digest, int64(info.Bytes))
	if e != nil {
		return info, nil, e
	}
	return info, f, nil
}

// DownloadName never uses a merchant-controlled suffix for the saved file.
func (a Attachment) DownloadName() string {
	ext := map[string]string{"application/pdf": ".pdf", "image/png": ".png", "image/jpeg": ".jpg"}[a.Mime]
	base := a.Name
	switch strings.ToLower(filepath.Ext(base)) {
	case ".pdf", ".png", ".jpeg", ".jpg":
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return base + ext
}
