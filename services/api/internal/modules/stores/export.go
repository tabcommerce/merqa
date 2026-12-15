package stores

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/themeproto"
)

// ThemeArchive is a checked theme library snapshot that streams as a ZIP.
type ThemeArchive interface {
	WriteTo(ctx context.Context, w io.Writer) error
}

type contentReader interface {
	ReadExportContent(context.Context, map[[sha256.Size]byte]int64) (map[[sha256.Size]byte][]byte, error)
}

type visitRows func(context.Context, uuid.UUID, func([]byte) error) error
type collection struct {
	name  string
	visit visitRows
}
type archiveConcept struct {
	name, description string
	collections       []collection
}

type pageKey = struct {
	AfterKey []byte
	PageSize int32
}
type exportRow = struct{ NextKey, Item []byte }

// The SQLc projections share these two shapes. Cursors preserve native key
// types (including composite keys); the emitted public row never carries them.
func pages[P ~pageKey, R ~exportRow](read func(context.Context, P) ([]R, error)) visitRows {
	return func(ctx context.Context, store uuid.UUID, visit func([]byte) error) error {
		// The last row of a full read is lookahead for the next inclusive seek.
		const pageSize = 128
		key := pageKey{PageSize: pageSize}
		for {
			rows, err := read(ctx, P(key))
			if err != nil {
				return err
			}
			more := len(rows) == pageSize
			if more {
				key.AfterKey = exportRow(rows[pageSize-1]).NextKey
				rows = rows[:pageSize-1]
			}
			for _, r := range rows {
				if err = visit(exportRow(r).Item); err != nil {
					return err
				}
			}
			if !more {
				return nil
			}
		}
	}
}

// Every singleton query is restricted by the table's unique store key.
func singleton(read func(context.Context) ([][]byte, error)) visitRows {
	return func(ctx context.Context, store uuid.UUID, visit func([]byte) error) error {
		rows, err := read(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := visit(r); err != nil {
				return err
			}
		}
		return nil
	}
}

// Export performs the existing pre-header checks. The download takes its
// relational snapshot only when the handler starts writing.
func (s *Service) Export(ctx context.Context, id uuid.UUID) (func(context.Context, io.Writer) error, error) {
	if _, err := sqlc.New(s.deps.DB).ExportStoreIdentity(ctx); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if s.deps.PrepareThemeExport == nil {
		return nil, errors.New("theme export is unavailable")
	}
	themes, err := s.deps.PrepareThemeExport(ctx, id)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, w io.Writer) error {
		dir, err := os.MkdirTemp("", "merqa-export-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		concepts, err := s.stageConfiguration(ctx, id, dir)
		if err != nil {
			return err
		}

		archive := zip.NewWriter(w)
		manifest := map[string]string{
			"manifest.json": "Archive format and guide to every member.",
			"store.json":    "Store identity, WordPress address and storefront domains.",
			"themes.zip":    "Current saved themes, their manifest, market overrides, files and assets.",
			"content.json":  "Historical theme and merchant font file bodies, keyed by SHA-256 (base64).",
		}
		names := []string{"store.json"}
		for _, c := range concepts {
			manifest[c.name] = c.description
			names = append(names, c.name)
		}
		type receipt struct {
			Bytes  int64  `json:"bytes"`
			SHA256 string `json:"sha256"`
		}
		integrity := make(map[string]receipt, len(manifest)-1)
		writeMember := func(name string, method uint16, write func(io.Writer) error) error {
			out, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: method})
			if err != nil {
				return err
			}
			h := sha256.New()
			var n exportByteCount
			if err := write(io.MultiWriter(out, h, &n)); err != nil {
				return err
			}
			integrity[name] = receipt{int64(n), hex.EncodeToString(h.Sum(nil))}
			return nil
		}
		for _, name := range names {
			if err := writeMember(name, zip.Deflate, func(out io.Writer) error { return copyMember(ctx, out, dir, name) }); err != nil {
				return err
			}
		}
		if err := writeMember("content.json", zip.Deflate, func(out io.Writer) error { return writeContent(ctx, dir, themes, out) }); err != nil {
			return err
		}
		if err := writeMember("themes.zip", zip.Store, func(out io.Writer) error { return themes.WriteTo(ctx, out) }); err != nil {
			return err
		}
		// Only publish the inventory once every member has streamed successfully.
		out, err := archive.Create("manifest.json")
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err = enc.Encode(struct {
			Version   int                `json:"archive_version"`
			Store     uuid.UUID          `json:"store_id"`
			Files     map[string]string  `json:"files"`
			Integrity map[string]receipt `json:"integrity"`
			Absent    string             `json:"deliberately_absent"`
		}{2, id, manifest, integrity, "Platform credentials, sealed configuration, password and session material, internal jobs and private third-party records are omitted. Authored theme and template files are included as saved. This is the store's configuration: products, orders, customers, catalogs and prices, SEO, redirects, custom data and original media are not part of it."}); err != nil {
			return err
		}
		return archive.Close()
	}, nil
}

type exportByteCount int64

func (n *exportByteCount) Write(p []byte) (int, error) {
	*n += exportByteCount(len(p))
	return len(p), nil
}

func copyMember(ctx context.Context, out io.Writer, dir, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(out, in)
	return err
}

// Stage metadata on private temporary storage so a slow download or object
// store never holds the repeatable-read transaction open. Bodies stream later.
func (s *Service) stageConfiguration(ctx context.Context, id uuid.UUID, dir string) ([]archiveConcept, error) {
	tx, err := s.deps.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	concepts := archiveConcepts(q)
	if err := stage(dir, "store.json", func(w io.Writer) error { return s.writeStore(ctx, q, id, w) }); err != nil {
		return nil, err
	}
	for _, c := range concepts {
		if err := stage(dir, c.name, func(w io.Writer) error { return writeConcept(ctx, c, id, w) }); err != nil {
			return nil, fmt.Errorf("%s: %w", c.name, err)
		}
	}
	if err := stage(dir, "body-index", func(w io.Writer) error { return indexContent(ctx, q, id, w) }); err != nil {
		return nil, err
	}
	return concepts, tx.Commit(ctx)
}

func stage(dir, name string, write func(io.Writer) error) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	if err = write(w); err == nil {
		err = w.Flush()
	}
	return errors.Join(err, f.Close())
}

func (s *Service) writeStore(ctx context.Context, q *sqlc.Queries, id uuid.UUID, w io.Writer) error {
	st, err := q.ExportStoreIdentity(ctx)
	if err != nil {
		return err
	}
	// Preserve the store.json field names, order of domains and URL rules.
	name, _ := json.Marshal(st.Name)
	if _, err = fmt.Fprintf(w, "{\n  \"schema_version\": 1,\n  \"id\": %q,\n  \"name\": %s,\n  \"domains\": ", id.String(), name); err != nil {
		return err
	}
	err = writeArray(w, func(emit func([]byte) error) error {
		return pages(q.ExportDomains)(ctx, id, func(row []byte) error {
			var d Domain
			if err := json.Unmarshal(row, &d); err != nil {
				return err
			}
			d.URL = s.deps.Origin.StorefrontURL(d.Host, d.Kind == "platform")
			raw, err := json.Marshal(d)
			if err != nil {
				return err
			}
			return emit(raw)
		})
	})
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, "\n}\n")
	return err
}

func writeConcept(ctx context.Context, c archiveConcept, id uuid.UUID, w io.Writer) error {
	if _, err := io.WriteString(w, "{\n"); err != nil {
		return err
	}
	for i, s := range c.collections {
		if i > 0 {
			if _, err := io.WriteString(w, ",\n"); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "  %q: ", s.name); err != nil {
			return err
		}
		if err := writeArray(w, func(emit func([]byte) error) error { return s.visit(ctx, id, emit) }); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "\n}\n")
	return err
}

func writeArray(w io.Writer, visit func(func([]byte) error) error) error {
	if _, err := io.WriteString(w, "["); err != nil {
		return err
	}
	separator := "\n    "
	if err := visit(func(row []byte) error {
		if _, err := io.WriteString(w, separator); err != nil {
			return err
		}
		separator = ",\n    "
		_, err := w.Write(row)
		return err
	}); err != nil {
		return err
	}
	_, err := io.WriteString(w, "]")
	return err
}

func indexContent(ctx context.Context, q *sqlc.Queries, id uuid.UUID, w io.Writer) error {
	key := []byte{}
	enc := json.NewEncoder(w)
	for {
		rows, err := q.ExportContentRefs(ctx, key)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		key = rows[len(rows)-1].Sha256
	}
}

func writeContent(ctx context.Context, dir string, themes ThemeArchive, w io.Writer) error {
	f, err := os.Open(filepath.Join(dir, "body-index"))
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	return writeArray(w, func(emit func([]byte) error) error {
		for {
			// Bound the combined body reads by count and bytes, even for large assets.
			batch := map[[sha256.Size]byte]int64{}
			var order [][sha256.Size]byte
			var size int64
			for len(order) < 32 && size < 4<<20 {
				var ref sqlc.ExportContentRefsRow
				err := dec.Decode(&ref)
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
				if len(ref.Sha256) != sha256.Size || ref.Size < 0 || ref.Size > themeproto.MaxAssetBytes {
					return errors.New("invalid archived file reference")
				}
				hash := [sha256.Size]byte(ref.Sha256)
				batch[hash] = int64(ref.Size)
				order = append(order, hash)
				size += int64(ref.Size)
			}
			if len(order) == 0 {
				return nil
			}
			reader, ok := themes.(contentReader)
			if !ok {
				return errors.New("historical file storage is unavailable")
			}
			bodies, err := reader.ReadExportContent(ctx, batch)
			if err != nil {
				return err
			}
			for _, hash := range order {
				body, ok := bodies[hash]
				if !ok || int64(len(body)) != batch[hash] || sha256.Sum256(body) != hash {
					return errors.New("missing or corrupt archived file")
				}
				row, err := json.Marshal(struct {
					Hash string `json:"sha256"`
					Body []byte `json:"content_base64"`
				}{hex.EncodeToString(hash[:]), body})
				if err != nil {
					return err
				}
				if err = emit(row); err != nil {
					return err
				}
			}
		}
	})
}
