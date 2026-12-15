package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
)

var (
	errProbeWrite             = &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "media_probe_write_failed", Message: "Merqa could not verify a signed write to the bucket."}
	errProbePrivateReadable   = &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "media_probe_private_readable", Message: "The private test file was readable without credentials."}
	errProbePublicUnreadable  = &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "media_probe_public_unreadable", Message: "The public URL did not return the test file."}
	errProbeCleanup           = &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "media_probe_cleanup_failed", Message: "Merqa could not delete its test files."}
	errProbePrivateUnverified = &adminerr.Error{Status: http.StatusUnprocessableEntity, Code: "media_mode_unavailable", Message: "Merqa could not verify anonymous access to the private test file."}
)

type probeStore interface {
	Open(context.Context, string) (io.ReadCloser, int64, error)
	Prefix() string
	Put(context.Context, string, []byte, string) error
	Delete(context.Context, string) error
	AnonymousRead(context.Context, string, bool) (int, []byte, error)
}

func probe(ctx context.Context, store probeStore) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	prefix := store.Prefix() + ".merqa-probe/" + uuid.NewString() + "/"
	for _, kind := range []string{"private", "public"} {
		key := prefix + kind
		defer func() {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer stop()
			if store.Delete(cleanup, key) != nil {
				err = errProbeCleanup
			}
		}()
		challenge := []byte(uuid.NewString())
		if err := store.Put(ctx, key, challenge, "application/octet-stream"); err != nil {
			return errProbeWrite
		}
		if kind == "public" {
			status, body, err := store.AnonymousRead(ctx, key, false)
			if err != nil || status != 200 || !bytes.Equal(body, challenge) {
				return errProbePublicUnreadable
			}
			continue
		}
		private, _, err := store.Open(ctx, key)
		if err != nil {
			return errProbeWrite
		}
		content, readErr := io.ReadAll(io.LimitReader(private, int64(len(challenge))+1))
		closeErr := private.Close()
		if readErr != nil || closeErr != nil || !bytes.Equal(content, challenge) {
			return errProbeWrite
		}
		for _, origin := range []bool{false, true} {
			status, body, err := store.AnonymousRead(ctx, key, origin)
			if err == nil && status >= 200 && status < 300 && bytes.Equal(body, challenge) {
				return errProbePrivateReadable
			}
			if err != nil || (status != 403 && status != 401 && status != 404) {
				return errProbePrivateUnverified
			}
		}
	}
	return nil
}
