package bootstrap

import (
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/pgtest"
)

func TestMediaMetrics(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	metrics := new(enginemetrics.Snapshot)
	now := time.Unix(2000, 0)
	turn := mediaInspection(db, metrics, func() time.Time { return now })
	sample := func() string {
		t.Helper()
		if _, err := turn(ctx); err != nil {
			t.Fatal(err)
		}
		return metrics.Text(now)
	}

	exec(`INSERT INTO commerce.media_files(storage_key, size_bytes) VALUES ('media/a', NULL)`)
	if got := sample(); strings.Contains(got, "merqa_media_") {
		t.Fatal(got)
	}
	exec(`UPDATE commerce.media_files SET size_bytes=11;
        INSERT INTO commerce.media_files(storage_key, size_bytes, preview_url) VALUES
          ('media/a',11,'https://cdn.example/preview'),('media/a-small',4,NULL),
          ('stores/upload',13,NULL),(NULL,500,NULL),('',600,NULL);
        INSERT INTO public.merchant_media_uploads(id, request_id, content_type, body_bytes, source_sha256, state, reserved_at, expires_at, public_key)
          SELECT gen_random_uuid(),gen_random_uuid(),'image/png',n,sha256('input'),state,now(),now()+interval '1 minute',key
          FROM (VALUES (13,'ready','stores/upload'),(17,'ready','stores/other'),(50,'reserved','')) AS u(n,state,key);
        INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author)
          VALUES (gen_random_uuid(),1,1,5,'review','buyer');
        INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256)
          SELECT source_id,id,gen_random_uuid(),gen_random_uuid(),'image/png',80,sha256('input'),now(),now()+interval '1 minute',state,19,sha256('output')
          FROM commerce.review_records CROSS JOIN (VALUES ('ready'),('canceled')) AS u(state);
        INSERT INTO public.font_families(id,scope,handle,name,category,fallback,license,source)
          VALUES (gen_random_uuid(),'store','custom_font','Font','serif','serif','custom','upload');
        INSERT INTO public.font_faces(family_id,style,weight,subset,sha256,size,format)
          SELECT id,'normal',weight,'latin',sha256('font'),23,'woff2'
          FROM public.font_families CROSS JOIN (VALUES (400),(500)) AS w(weight) WHERE handle='custom_font'`)
	now = now.Add(5 * time.Minute)
	// 11 + 4 + 13 + 17 + 19 + 23
	good := sample()
	if !strings.Contains(good, "merqa_media_bytes 87\n") || !strings.Contains(good, "merqa_media_updated_timestamp_seconds 2300\n") {
		t.Fatal(good)
	}
	exec(`INSERT INTO commerce.media_files(storage_key, size_bytes) VALUES ('media/a', 12)`)
	now = now.Add(5 * time.Minute)
	if got := sample(); got != good {
		t.Fatalf("conflicting sizes replaced last good sample: %s", got)
	}
	exec(`DELETE FROM commerce.media_files WHERE size_bytes=12`)
	if got := sample(); got != good {
		t.Fatalf("repeated wake bypassed throttle: %s", got)
	}
	now = now.Add(5 * time.Minute)
	if got := sample(); !strings.Contains(got, "merqa_media_updated_timestamp_seconds 2900\n") {
		t.Fatal(got)
	}
}
