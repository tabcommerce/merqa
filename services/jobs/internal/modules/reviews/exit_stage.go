package reviews

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/csvdata"
)

// StageExit writes only local owner-private files from the caller's existing
// consistent snapshot. The count includes every durable row across all five
// arrays. The caller owns the empty private directory and discards it on error.
// This snapshot is not a pin or authorization to release an online archive.
func StageExit(ctx context.Context, tx pgx.Tx, store uuid.UUID, localDir string) (count int64, err error) {
	if tx == nil || store == uuid.Nil {
		return 0, errors.New("review exit requires a scoped snapshot")
	}
	q := sqlc.New(tx)
	consistent, err := q.ReviewExitConsistentSnapshot(ctx)
	if err != nil {
		return 0, err
	}
	if !consistent {
		return 0, errors.New("review exit needs a repeatable snapshot")
	}
	identity, err := q.ReviewExitIdentity(ctx)
	if err != nil {
		return 0, err
	}
	if identity != store {
		return 0, errors.New("review exit store identity mismatch")
	}
	open := func(name string) (*os.File, error) {
		return os.OpenFile(filepath.Join(localDir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	}
	f, err := open("reviews.json")
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	c, err := open("reviews.csv")
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	j := bufio.NewWriter(f)
	w := csv.NewWriter(c)
	w.UseCRLF = true
	if err = w.Write([]string{"source_id", "id", "product_id", "parent_id", "rating", "title", "body", "author", "author_email", "created_at", "status", "verified"}); err != nil {
		return 0, err
	}
	if _, err = fmt.Fprintf(j, `{"version":1,"store":"%s"`, store); err != nil {
		return 0, err
	}
	for _, section := range []string{"records", "receipts", "media"} {
		if _, err = fmt.Fprintf(j, `,"%s":[`, section); err != nil {
			return 0, err
		}
		cursor := sqlc.ReviewExitPageParams{Section: section}
		for {
			rows, e := q.ReviewExitPage(ctx, cursor)
			if e != nil {
				return 0, e
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				if cursor.HasCursor {
					if e = j.WriteByte(','); e != nil {
						return 0, e
					}
				}
				if _, e = j.Write(row.Payload); e != nil {
					return 0, e
				}
				if section == "records" {
					if e = writeExitCSV(w, row.Payload); e != nil {
						return 0, e
					}
				}
				cursor.HasCursor, cursor.AfterSource, cursor.AfterOrdinal, cursor.AfterSuffix = true, row.SourceID, row.Ordinal, row.Suffix
				count++
			}
		}
		if err = j.WriteByte(']'); err != nil {
			return 0, err
		}
	}
	if err = j.WriteByte('}'); err != nil {
		return 0, err
	}
	w.Flush()
	return count, errors.Join(j.Flush(), w.Error())
}

func writeExitCSV(w *csv.Writer, row []byte) error {
	var r struct {
		Source                      string `json:"source_id"`
		ID, Rating                  int64
		Product                     int64  `json:"product_id"`
		Parent                      *int64 `json:"parent_id"`
		Title, Body, Author, Status string
		Email                       string `json:"author_email"`
		Created                     string `json:"created_at"`
		Verified                    bool
	}
	if err := json.Unmarshal(row, &r); err != nil {
		return err
	}
	parent := ""
	if r.Parent != nil {
		parent = strconv.FormatInt(*r.Parent, 10)
	}
	return w.Write([]string{r.Source, strconv.FormatInt(r.ID, 10), strconv.FormatInt(r.Product, 10), parent, strconv.FormatInt(r.Rating, 10), csvdata.SpreadsheetCell(r.Title), csvdata.SpreadsheetCell(r.Body), csvdata.SpreadsheetCell(r.Author), csvdata.SpreadsheetCell(r.Email), r.Created, r.Status, strconv.FormatBool(r.Verified)})
}
