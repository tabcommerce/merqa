package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/storeidentity"
)

type rekeyBucket struct {
	objects assetstore.R2
	prefix  string
}

func rekeyBuckets() ([]rekeyBucket, error) {
	var out []rekeyBucket
	review, err := assetstore.ReviewObjectsFromEnv()
	if err != nil {
		return nil, err
	}
	exit, err := assetstore.ExitObjectsFromEnv()
	if err != nil {
		return nil, err
	}
	for _, config := range []struct {
		name     string
		prefixes []string
	}{
		{"MEDIA_R2_STAGING_", []string{"stores/"}}, {"MEDIA_R2_PUBLIC_", []string{"stores/", "media/"}},
	} {
		env := func(field string) string { return os.Getenv(config.name + field) }
		r := assetstore.R2{Endpoint: env("ENDPOINT"), Bucket: env("BUCKET"), AccessKeyID: env("ACCESS_KEY_ID"), SecretAccessKey: env("SECRET_ACCESS_KEY")}
		if r.Endpoint == "" && r.Bucket == "" && r.AccessKeyID == "" && r.SecretAccessKey == "" {
			continue
		}
		for _, prefix := range config.prefixes {
			out = append(out, rekeyBucket{r, prefix})
		}
	}
	if review.Bucket != "" {
		out = append(out, rekeyBucket{review, "stores/"})
	}
	if exit.Bucket != "" {
		out = append(out, rekeyBucket{exit, "exit/stores/"})
	}
	return out, nil
}

// The journal shares the identity row. A restarted command uses the committed
// identity to decide whether to recopy or continue deleting old objects.
func moveStore(ctx context.Context, db *pgxpool.Pool, id uuid.UUID, buckets []rekeyBucket) error {
	var locations [][]string
	for _, b := range buckets {
		locations = append(locations, []string{b.objects.Endpoint, b.objects.Bucket, b.prefix})
	}
	// Native library files use the local assets directory when no public R2 bucket is configured.
	localDir := ""
	if assets := os.Getenv("ASSETS_DIR"); assets != "" && os.Getenv("MEDIA_R2_PUBLIC_BUCKET") == "" {
		path, err := filepath.Abs(filepath.Join(assets, "media"))
		if err != nil {
			return err
		}
		localDir = path
		locations = append(locations, []string{"directory", localDir})
	}
	encoded, err := json.Marshal(locations)
	if err != nil {
		return err
	}
	var old, current uuid.UUID
	var pending bool
	if err := db.QueryRow(ctx, "SELECT store_id,rekey_from IS NOT NULL FROM public.store_identity WHERE singleton").Scan(&current, &pending); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return storeidentity.ErrIdentity
		}
		return err
	}
	initial := current
	if !pending {
		if _, err := storeidentity.Load(ctx, db, os.Getenv("MERQA_STORE_ID")); err != nil {
			return err
		}
		if current == id {
			return storeidentity.ErrArgument
		}
		for _, b := range buckets {
			keys, err := b.objects.ListPrefix(ctx, b.prefix+id.String()+"/", 1)
			if err != nil {
				return err
			}
			if len(keys) > 0 {
				return errors.New("replacement object prefix is occupied")
			}
		}
		if localDir != "" {
			_, err := os.Lstat(filepath.Join(localDir, id.String()))
			if err == nil {
				return errors.New("replacement media directory is occupied")
			}
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var from, to *uuid.UUID
		var storage *string
		err := tx.QueryRow(ctx, "SELECT store_id,rekey_from,rekey_to,rekey_storage FROM public.store_identity WHERE singleton FOR UPDATE").Scan(&current, &from, &to, &storage)
		if errors.Is(err, pgx.ErrNoRows) {
			return storeidentity.ErrIdentity
		}
		if err != nil {
			return err
		}
		if initial != current || (from != nil) != pending {
			return errors.New("identity changed during rekey preparation; retry")
		}
		old = current
		if from != nil {
			if to == nil || *to != id || storage == nil || *storage != string(encoded) {
				return errors.New("resume the pending rekey with the original storage configuration and destination")
			}
			old = *from
		}
		if raw := os.Getenv("MERQA_STORE_ID"); raw != "" {
			expected, err := uuid.Parse(raw)
			if err != nil {
				return storeidentity.ErrArgument
			}
			if old != expected && current != expected {
				return storeidentity.ErrIdentity
			}
		}
		if from != nil {
			return nil
		}
		if old == id {
			return storeidentity.ErrArgument
		}
		_, err = tx.Exec(ctx, "UPDATE public.store_identity SET rekey_from=$1,rekey_to=$2,rekey_storage=$3 WHERE singleton", old, id, string(encoded))
		return err
	})
	if err != nil {
		return err
	}
	migrate := func(cleanup bool) error {
		if localDir != "" {
			if err := rekeyLocalMedia(ctx, localDir, old, id, cleanup); err != nil {
				return err
			}
		}
		for _, b := range buckets {
			if err := b.objects.RekeyPrefix(ctx, b.prefix+old.String()+"/", b.prefix+id.String()+"/", cleanup); err != nil {
				return err
			}
		}
		return nil
	}
	if current != id {
		if err := migrate(false); err != nil {
			return err
		}
		if err := switchStore(ctx, db, old, id); err != nil {
			return err
		}
	}
	if err := migrate(true); err != nil {
		return err
	}
	_, err = db.Exec(ctx, "UPDATE public.store_identity SET rekey_from=NULL,rekey_to=NULL,rekey_storage=NULL WHERE rekey_from=$1 AND store_id=$2", old, id)
	return err
}
