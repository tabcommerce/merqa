package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
)

// storeKeys emits a complete new installation's secrets. Never log the body.
func storeKeys(w io.Writer) error {
	var out strings.Builder
	fmt.Fprintln(&out, "MERQA_STORE_ID="+uuid.NewString())
	for _, name := range []string{"DB_OWNER_PASSWORD", "RUNTIME_PASSWORD", "PAYMENT_PASSWORD", "CUSTOMER_CODE_MAIL_KEY", "ADMIN_SETUP_TOKEN"} {
		var raw [32]byte
		rand.Read(raw[:])
		fmt.Fprintf(&out, "%s=%x\n", name, raw)
	}
	put := func(name string, v []byte) { fmt.Fprintln(&out, name+"="+base64.StdEncoding.EncodeToString(v)) }
	var root [32]byte
	rand.Read(root[:])
	put("KEY_DERIVATION_ROOT", root[:])
	for _, key := range []string{"SEALING_KEY", "PAYMENTS_SEALING_KEY"} {
		priv, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		pub := priv.PublicKey().Bytes()
		put(key, append(priv.Bytes(), pub...))
		if key == "SEALING_KEY" {
			put("STOREFRONT_SEALING_PUBLIC_KEY", pub)
		}
	}
	for _, p := range []string{"ADMIN", "STOREFRONT", "JOBS"} {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		put(p+"_PAYMENTS_SIGNING_SEED", priv.Seed())
		put("PAYMENTS_"+p+"_VERIFY_KEY", pub)
	}
	_, err := io.WriteString(w, out.String())
	return err
}
