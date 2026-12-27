package storeexit

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestFormsRoundTrip(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO commerce.forms(id,title,handle,status,fields,create_key,create_digest) VALUES(10,'Contact','contact','active','[]','key','digest'); INSERT INTO commerce.form_submissions(id,form_id,revision,values_json,email_normalized,mail_state) VALUES(22,10,1,'{"old":"historical"}','x@example.com', 'sent'); UPDATE commerce.forms SET title='Revised' WHERE id=10`)
	if err != nil {
		t.Fatal(err)
	}
	type member struct {
		c   bundleCodec
		raw bytes.Buffer
		n   int64
	}
	var members []*member
	for _, c := range bundleCodecs {
		if c.name == "forms.json" || c.name == "form-submissions.json" {
			m := &member{c: c}
			m.n, err = c.write(ctx, sqlc.New(db), uuid.Nil, time.Time{}, &m.raw)
			if err != nil || m.n != 1 {
				t.Fatal(c.name, m.n, err)
			}
			members = append(members, m)
		}
	}
	if len(members) != 2 {
		t.Fatal("missing members")
	}
	if _, err = db.Exec(ctx, `DELETE FROM commerce.forms`); err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.c.name == "forms.json" {
			if bytes.Count(m.raw.Bytes(), []byte(`"definition_digest"`)) != 2 {
				t.Fatal("current or historical digest absent")
			}
			for _, original := range []string{"Contact", "Revised"} {
				changed := bytes.Replace(m.raw.Bytes(), []byte(original), []byte("Unverified"), 1)
				if err = m.c.restore(ctx, exitrestore.New(db), uuid.Nil, time.Time{}, bytes.NewReader(changed), m.n); err == nil {
					t.Fatal("restored changed definition", original)
				}
			}
		}
		if err = m.c.restore(ctx, exitrestore.New(db), uuid.Nil, time.Time{}, bytes.NewReader(m.raw.Bytes()), m.n); err != nil {
			t.Fatal(err)
		}
		var after bytes.Buffer
		n, e := m.c.write(ctx, sqlc.New(db), uuid.Nil, time.Time{}, &after)
		if e != nil || n != 1 || !bytes.Equal(after.Bytes(), m.raw.Bytes()) {
			t.Fatal("round trip changed", m.c.name, e)
		}
	}
}
