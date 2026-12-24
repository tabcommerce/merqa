// Command extension-pack signs a theme and checkout extension directory.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"tabcommerce.io/platform/externalapp"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "extension-pack:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	var r externalapp.Release
	flags := flag.NewFlagSet("extension-pack", flag.ContinueOnError)
	gen := flags.Bool("generate-key", false, "create a new private seed and print its public key")
	keyPath := flags.String("key", "", "path to the private signing seed")
	dir := flags.String("dir", "", "extension source directory")
	dev := flags.Bool("development", false, "allow loopback HTTP URLs")
	flags.StringVar(&r.ClientID, "client-id", "", "exact app client ID")
	flags.StringVar(&r.Version, "version", "", "release version")
	flags.Int64Var(&r.Sequence, "sequence", 0, "positive release sequence")
	flags.StringVar(&r.AssetURL, "asset-url", "", "versioned public asset base URL")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keyPath == "" || flags.NArg() != 0 {
		return errors.New("provide -key and no positional arguments")
	}
	if *gen {
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(*keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := fmt.Fprintln(f, base64.RawURLEncoding.EncodeToString(key.Seed()))
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, base64.RawURLEncoding.EncodeToString(pub))
		return err
	}
	if *dir == "" {
		return errors.New("provide -dir")
	}
	f, err := os.Open(*keyPath)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return err
	}
	seed, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimSpace(string(raw)))
	if len(raw) >= 128 || err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("invalid signing seed")
	}
	r.Files, err = readFiles(*dir)
	if err != nil {
		return err
	}
	b, err := externalapp.SignRelease(r, ed25519.NewKeyFromSeed(seed), *dev)
	if err != nil {
		return err
	}
	_, err = out.Write(b)
	return err
}

func readFiles(dir string) (map[string]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(map[string]string)
	var total int
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.Contains(path, "/") {
				return fmt.Errorf("nested directory %q", path)
			}
			return nil
		}
		if !d.Type().IsRegular() || len(files) >= externalapp.MaxReleaseFiles {
			return fmt.Errorf("unexpected entry %q", path)
		}
		f, err := root.FS().Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, externalapp.MaxReleaseFileBytes+1))
		if err != nil {
			return err
		}
		total += len(b)
		if len(b) > externalapp.MaxReleaseFileBytes || total > externalapp.MaxReleasePayloadBytes {
			return fmt.Errorf("release too large at %q", path)
		}
		files[path] = string(b)
		return nil
	})
	return files, err
}
