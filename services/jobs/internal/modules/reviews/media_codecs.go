package reviews

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	model "tabcommerce.io/domain/reviews"
)

func webPCommand(ctx context.Context, platform string) (*exec.Cmd, error) {
	// ImageMagick 7's convert alias prints a deprecation warning on stderr.
	// Keep rejecting all diagnostics and use its native entry point instead.
	tool, err := exec.LookPath("magick")
	if errors.Is(err, exec.ErrNotFound) {
		tool, err = exec.LookPath("convert")
	}
	if err != nil {
		return nil, err
	}
	// Force the WebP coder on both pipes. No upload-controlled paths, delegates
	// or disk-backed pixel cache.
	args := []string{"-regard-warnings", "-limit", "thread", "1", "-limit", "memory", "256MiB",
		"-limit", "map", "0", "-limit", "disk", "0", "webp:-", "-strip", "webp:-"}
	if platform == "darwin" {
		return exec.CommandContext(ctx, tool, args...), nil
	}
	// Linux must also limit allocations made outside ImageMagick's pixel cache.
	args = append([]string{"--as=1073741824", "--", tool}, args...)
	return exec.CommandContext(ctx, "prlimit", args...), nil
}

func encodeWebP(ctx context.Context, b []byte) ([]byte, error) {
	deadline, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd, err := webPCommand(deadline, runtime.GOOS)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "review-webp-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cmd.Env = []string{"LC_ALL=C", "MAGICK_THREAD_LIMIT=1", "MAGICK_TMPDIR=" + dir, "TMPDIR=" + dir}
	cmd.Stdin = bytes.NewReader(b)
	out := mediaBuffer{limit: model.MaxPhotoBytes}
	diagnostics := mediaBuffer{limit: 4096}
	cmd.Stdout = &out
	cmd.Stderr = &diagnostics
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var exit *exec.ExitError
	if deadline.Err() != nil || errors.As(err, &exit) || len(diagnostics.Bytes()) > 0 {
		return nil, model.ErrInvalidMedia
	}
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func cleanWebP(ctx context.Context, b []byte) ([]byte, error) {
	// The RIFF length excludes trailing garbage. Inspect still-image canvas and
	// frame headers first, not an optional metadata claim about dimensions.
	if len(b) < 12 || len(b) > model.MaxPhotoBytes {
		return nil, model.ErrInvalidMedia
	}
	end := 8 + int64(binary.LittleEndian.Uint32(b[4:8]))
	if end < 20 || end > int64(len(b)) {
		return nil, model.ErrInvalidMedia
	}
	b = b[:end]
	// Do not pass profiles or arbitrary ancillary chunks to the native decoder.
	pixels := make([]byte, 12, len(b))
	copy(pixels, b[:12])
	frames := 0
	for chunks := b[12:]; len(chunks) > 0; {
		if len(chunks) < 8 {
			return nil, model.ErrInvalidMedia
		}
		n := int64(binary.LittleEndian.Uint32(chunks[4:8]))
		padded := n + n%2
		if padded > int64(len(chunks)-8) {
			return nil, model.ErrInvalidMedia
		}
		data := chunks[8 : 8+n]
		kind := string(chunks[:4])
		chunk := chunks[:8+padded]
		chunks = chunks[8+padded:]
		switch kind {
		case "VP8X":
			if len(data) != 10 || data[0]&2 != 0 || !reviewDimensions(1+le24(data[4:7]), 1+le24(data[7:10])) {
				return nil, model.ErrInvalidMedia
			}
		case "VP8 ":
			if len(data) < 10 || !bytes.Equal(data[3:6], []byte{0x9d, 0x01, 0x2a}) || !reviewDimensions(int(binary.LittleEndian.Uint16(data[6:8])&0x3fff), int(binary.LittleEndian.Uint16(data[8:10])&0x3fff)) {
				return nil, model.ErrInvalidMedia
			}
			frames++
		case "VP8L":
			if len(data) < 5 || data[0] != 0x2f {
				return nil, model.ErrInvalidMedia
			}
			dims := binary.LittleEndian.Uint32(data[1:5])
			if !reviewDimensions(1+int(dims&0x3fff), 1+int(dims>>14&0x3fff)) {
				return nil, model.ErrInvalidMedia
			}
			frames++
		case "ALPH":
		case "ANIM", "ANMF":
			return nil, model.ErrInvalidMedia
		default:
			continue
		}
		pixels = append(pixels, chunk...)
		if kind == "VP8X" {
			pixels[len(pixels)-10] &= 0x10
		}
	}
	if frames != 1 {
		return nil, model.ErrInvalidMedia
	}
	binary.LittleEndian.PutUint32(pixels[4:], uint32(len(pixels)-8))
	out, err := encodeWebP(ctx, pixels)
	if err != nil {
		return nil, err
	}
	if http.DetectContentType(out) != "image/webp" {
		return nil, model.ErrInvalidMedia
	}
	return out, nil
}

func le24(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }

func checkVideo(ctx context.Context, b []byte, mime string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(b) > model.MaxVideoBytes {
		return model.ErrInvalidMedia
	}
	deadline, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	valid := mime == "video/mp4" && reviewMP4(deadline, b) || mime == "video/webm" && reviewWebM(deadline, b)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !valid || deadline.Err() != nil {
		return model.ErrInvalidMedia
	}
	return nil
}
