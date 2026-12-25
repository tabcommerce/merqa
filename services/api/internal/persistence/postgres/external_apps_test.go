package postgres_test

import (
	"crypto/sha256"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

const memberSQL = `INSERT INTO users(email,name,password_hash) VALUES ('xa@example.org','test','hash');
INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM users WHERE email='xa@example.org';`
const appSQL = `INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
VALUES('app',gen_random_uuid(),'demo',sha256('mq_at_example'),'{products.read}',now(),now()+interval '1 hour',now());
INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash,installer_id)
SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo',scopes,id,sha256('family'),sha256('mq_rt_example'),(SELECT id FROM users WHERE email='xa@example.org') FROM integration_tokens WHERE kind='app';`

func TestExternalAppConstraintsRejectIllegalStates(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	exec(t, db, memberSQL+appSQL)
	for _, q := range []string{
		"UPDATE external_apps SET state='unknown'",
		"UPDATE external_apps SET state='uninstalled',uninstalled_at=now(),purge_at=now()",
		"UPDATE external_apps SET state='uninstalled',uninstalled_at=now(),purge_at=now(),family_hash=NULL,refresh_hash=NULL",
		"UPDATE external_apps SET credential_state='reauthorization_required'",
		"UPDATE external_apps SET metafield_namespace='app_X'",
		"UPDATE external_apps SET metadata=repeat('a',32769)::bytea",
		"UPDATE external_apps SET token_id=NULL",
		"UPDATE external_apps SET previous_refresh_hash='x'",
		"DELETE FROM external_apps",
		"DELETE FROM integration_tokens",
		"INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window) VALUES('app',gen_random_uuid(),'orphan',sha256('orphan'),'{products.read}',now(),now(),now())",
	} {
		_, err := db.Exec(t.Context(), q)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || !strings.HasPrefix(pe.Code, "23") {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for col, fields := range map[string]string{
		"client_id":           "client_id,name,metadata,manifest_digest,NULL",
		"metafield_namespace": "'https://example.org/2',name,metadata,manifest_digest,metafield_namespace",
	} {
		_, err := db.Exec(t.Context(), `INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT `+fields+`,scopes,gen_random_uuid(),sha256('f2'),sha256('r2') FROM external_apps`)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "23505" || !strings.Contains(pe.ConstraintName, col) {
			t.Fatalf("%s: %v", col, err)
		}
	}
}

func TestExternalAppSurvivesInstallerRemoval(t *testing.T) {
	for _, q := range []string{"DELETE FROM memberships", "DELETE FROM users"} {
		db := pgtest.IsolatedPool(t)
		exec(t, db, memberSQL+appSQL)
		exec(t, db, q)
		var ok bool
		if err := db.QueryRow(t.Context(), "SELECT installer_id IS NULL AND revoked_at IS NULL AND user_id IS NULL FROM external_apps a JOIN integration_tokens t ON t.id=a.token_id").Scan(&ok); err != nil || !ok {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestExternalAppMigrationsRoundTrip(t *testing.T) {
	db := pgtest.PristinePool(t)
	migration := func(f string) string {
		b, e := os.ReadFile("../../../../../db/migrations/" + f + ".sql")
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	down := migration("000033_integration_kind.down")
	// The support revocation trigger depends on the integration kind.
	exec(t, db, migration("000058_support_availability.down")+
		migration("000057_support_alert.down")+
		migration("000056_support_capacity.down")+
		migration("000055_support_operations.down")+
		migration("000054_support_duty.down")+
		migration("000053_support_inbox.down")+
		migration("000052_link_support.down")+migration("000051_online_app_access.down")+migration("000050_external_app_runtime.down")+migration("000049_support.down")+migration("000035_app_metafield_namespace.down")+down+migration("000032_external_apps.down"))
	exec(t, db, memberSQL+`INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window) SELECT gen_random_uuid(),id,'owner','{products.read}',sha256('key'),now(),now(),now() FROM users`)
	exec(t, db, migration("000032_external_apps.up")+migration("000033_integration_kind.up")+migration("000035_app_metafield_namespace.up")+migration("000049_support.up")+migration("000050_external_app_runtime.up")+migration("000051_online_app_access.up")+migration("000052_link_support.up")+
		migration("000053_support_inbox.up")+
		migration("000054_support_duty.up")+
		migration("000055_support_operations.up")+
		migration("000056_support_capacity.up")+
		migration("000057_support_alert.up")+
		migration("000058_support_availability.up"))
	var ok bool
	if err := db.QueryRow(t.Context(), "SELECT kind='owner' AND user_id IS NOT NULL AND token_hash=sha256('key') FROM integration_tokens").Scan(&ok); err != nil || !ok {
		t.Fatalf("owner: %v", err)
	}
	exec(t, db, appSQL)
	if _, err := db.Exec(t.Context(), down); err == nil || !strings.Contains(err.Error(), "external apps") {
		t.Fatalf("unsafe down: %v", err)
	}
}

func TestExternalAppExcludedFromOwnerKeys(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	exec(t, db, appSQL)
	q := sqlc.New(db)
	n, err := q.CountActiveIntegrationTokens(t.Context(), pgtype.Timestamptz{Time: time.Now(), Valid: true})
	if err != nil || n != 0 {
		t.Fatalf("owner quota %d: %v", n, err)
	}
	rows, err := q.ListIntegrationTokens(t.Context())
	if err != nil || len(rows) != 0 {
		t.Fatalf("owner keys %d: %v", len(rows), err)
	}
}

func TestExternalAppCodeAndRevocation(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	exec(t, db, memberSQL+appSQL+`
 INSERT INTO external_app_codes(code_hash,client_id,redirect_uri,code_challenge,scopes,consented_by,metadata,manifest_digest,expires_at)
 SELECT sha256('code'),client_id,'https://example.org/cb',repeat('A',43),scopes,installer_id,metadata,manifest_digest,now()+interval '5 minutes' FROM external_apps`)
	q := sqlc.New(db)
	app, err := q.ExternalAppByClient(ctx, "https://example.org/app")
	if err != nil {
		t.Fatal(err)
	}
	stamp := pgtype.Timestamptz{Time: time.Now(), Valid: true}
	hash := sha256.Sum256([]byte("code"))
	for _, want := range []int64{1, 0} {
		n, err := q.RedeemExternalAppCode(ctx, sqlc.RedeemExternalAppCodeParams{CodeHash: hash[:], Stamp: stamp, Installation: app.ID})
		if err != nil || n != want {
			t.Fatalf("redeemed %d: %v", n, err)
		}
	}
	if n, err := q.RevokeExternalAppCredentials(ctx, sqlc.RevokeExternalAppCredentialsParams{ID: app.ID, RevokedAt: stamp}); err != nil || n != 1 {
		t.Fatalf("revoked %d: %v", n, err)
	}
	var ok bool
	if err = db.QueryRow(ctx, `SELECT credential_state='reauthorization_required' AND state='installed' AND revoked_at IS NOT NULL AND family_hash IS NULL AND refresh_hash IS NULL FROM external_apps a JOIN integration_tokens t ON t.id=a.token_id`).Scan(&ok); err != nil || !ok {
		t.Fatalf("revocation: %v", err)
	}
}

func TestActiveAppExtensions(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	exec(t, db, memberSQL+appSQL+`INSERT INTO public.external_app_releases(app_id,manifest_digest,active,high_water) SELECT id,manifest_digest,'{}',1 FROM external_apps`)
	for i, q := range []string{"UPDATE integration_tokens SET expires_at=now()", "UPDATE memberships SET suspended_at=now()"} {
		exec(t, db, q)
		var count int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM public.active_app_extensions").Scan(&count); err != nil || count != 1-i {
			t.Fatalf("active %d: %v", count, err)
		}
	}
}
