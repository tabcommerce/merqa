package media

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// testPDF is a one-page document with a correct xref table. extra is added to the page dictionary.
func testPDF(extra string, objects ...string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	objects = append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << >> " + extra + " >>",
	}, objects...)
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}

// Debian 12 and 13 and Ubuntu 22.04 and 24.04 package qpdf before 12.3, which exits 2 on --global.
func TestPDFValidationAcrossQPDFReleases(t *testing.T) {
	const limits = "--global --parser-max-nesting=100 --parser-max-container-size=200000 --max-stream-filters=8 -- "
	for _, tc := range []struct{ name, options, want string }{
		{"before 12.3", "exit 2", "--suppress-recovery --check "},
		{"from 12.3", "exit 0", limits + "--suppress-recovery --check "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "log")
			script := "#!/bin/sh\ncase \"$1\" in --help=*) " + tc.options + ";; esac\n" +
				"{ echo \"$*\"; ulimit -v; echo \"secret=$SEALING_KEY\"; } >'" + log + "'\n"
			if err := os.WriteFile(filepath.Join(dir, "qpdf"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("SEALING_KEY", "store-secret")
			err := validatePDF(t.Context(), testPDF(""))
			if runtime.GOOS != "linux" && tc.options == "exit 2" {
				if !errors.Is(err, ErrPDFValidatorUnavailable) {
					t.Fatalf("unbounded parser ran: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			out, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(string(out), "\n")
			if !strings.HasPrefix(lines[0], tc.want) {
				t.Errorf("arguments: %s", lines[0])
			}
			if runtime.GOOS == "linux" && lines[1] != strconv.Itoa(codecAddressSpace>>10) {
				t.Errorf("address space: %s KiB", lines[1])
			}
			if lines[2] != "secret=" {
				t.Error("the parser received the store's environment")
			}
		})
	}
}

func TestInstalledQPDFRejectsHostileDocuments(t *testing.T) {
	if _, err := exec.LookPath("qpdf"); err != nil {
		t.Skip("requires qpdf")
	}
	stream := func(filter string, data []byte) string {
		return fmt.Sprintf("<< /Length %d /Filter %s >>\nstream\n%s\nendstream", len(data), filter, data)
	}
	deflate := func(chunks int, chunk []byte) []byte {
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		for range chunks {
			_, _ = w.Write(chunk)
		}
		_ = w.Close()
		return b.Bytes()
	}
	page := stream("/FlateDecode", deflate(1, []byte("q Q\n")))
	many := make([]string, 20_000)
	for i := range many {
		many[i] = "<< /Type /Annot /Rect [0 0 10 10] >>"
	}
	for _, tc := range []struct {
		name string
		body []byte
		want error
	}{
		{"page", testPDF("/Contents 4 0 R", page), nil},
		{"many objects", testPDF("/Contents 4 0 R", append([]string{page}, many...)...), nil},
		{"broken xref", bytes.Replace(testPDF(""), []byte("startxref"), []byte("bad-xref!"), 1), errInvalidFile},
		{"spoofed", []byte("%PDF-1.7\n<html></html>\n%%EOF"), errInvalidFile},
		{"deep nesting", testPDF("", "<< /X "+strings.Repeat("[", 100_000)+strings.Repeat("]", 100_000)+" >>"), errInvalidFile},
		{"decompression bomb", testPDF("/Contents 4 0 R", stream("/FlateDecode", deflate(2048, bytes.Repeat([]byte(" "), 1<<20)))), errInvalidFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validatePDF(t.Context(), tc.body); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
