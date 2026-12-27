package forms

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	pow "tabcommerce.io/storefront/internal/modules/challenge"
)

func TestSubmissionValidatesAgainstDefinition(t *testing.T) {
	fields := []Field{{ID: "email", Type: "email", Required: true}, {ID: "body", Type: "text"}}
	for _, raw := range []string{`{}`, `{"email":false}`, `{"email":"bad"}`, `{"email":"x@example.com","unknown":true}`, `{"email":"x@example.com","body":"` + strings.Repeat("a", 65536) + `"}`} {
		if _, err := validate(fields, json.RawMessage(raw)); err == nil {
			t.Fatal("accepted invalid values")
		}
	}
	email, err := validate(fields, json.RawMessage(`{"email":"X@example.com"}`))
	if err != nil || email != "x@example.com" {
		t.Fatal(email, err)
	}
}
func TestAbuseControlsRunBeforeWrite(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	proofs, err := pow.New(bytes.Repeat([]byte{1}, 32), time.Now, pow.PostgresReplayGuard(db))
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db, Proofs: proofs, Host: func(context.Context, string) (uuid.UUID, error) { return store, nil }})
	_, err = db.Exec(ctx, `INSERT INTO commerce.forms(id,title,handle,status,fields,create_key,create_digest) VALUES(1,'Contact','contact','active','[{"key":"body","type":"text","required":true}]','key','digest')`)
	if err != nil {
		t.Fatal(err)
	}
	challenge, err := proofs.Issue(pow.Scope{Store: store, Host: "shop.test", Action: "form"}, 14)
	if err != nil {
		t.Fatal(err)
	}
	token := ""
	for i := 0; ; i++ {
		token = challenge.Token + ":" + strconv.Itoa(i)
		sum := sha256.Sum256([]byte(token))
		if sum[0] == 0 && sum[1]>>2 == 0 {
			break
		}
	}
	in := Submission{Revision: 1, Values: json.RawMessage(`{"body":"Hello"}`)}
	submit := func(ip string) error { return s.Submit(ctx, "shop.test", ip, 1, in) }
	if err = submit("192.0.2.1"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	in.Proof = token
	in.Website = "bot"
	if err = submit("192.0.2.1"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	in.Website = ""
	now := time.Now()
	for i := 0; i < 4; i++ {
		if !s.allow("192.0.2.1", 1, now) {
			t.Fatal(i)
		}
	}
	if err = submit("192.0.2.1"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.form_submissions`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = submit("192.0.2.2"); err != nil {
		t.Fatal(err)
	}
	if err = submit("192.0.2.2"); !errors.Is(err, ErrRefused) {
		t.Fatal("replayed proof", err)
	}
	if s.allow("192.0.2.1", 1, now) || !s.allow("192.0.2.1", 1, now.Add(2*time.Minute)) {
		t.Fatal("token refill")
	}
}
