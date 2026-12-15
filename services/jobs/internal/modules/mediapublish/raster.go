package mediapublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/merchantmedia"
)

//go:embed policy.xml
var rasterPolicy []byte

var rasterFormats = map[string]string{
	"image/jpeg": "JPEG",
	"image/png":  "PNG",
	"image/webp": "WEBP",
	"image/gif":  "GIF",
	"image/avif": "AVIF",
}

func ValidateRasterTool(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), toolProbeTimeout)
	defer cancel()
	dir, err := rasterDirectory()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	version, err := rasterCommand(ctx, path, dir, "-version").Output()
	if err != nil || !supportedImageMagickVersion(string(version)) {
		return errors.New("media publication requires ImageMagick 7.1+")
	}
	policies, err := rasterCommand(ctx, path, dir, "-list", "policy").Output()
	if err != nil || !bytes.Contains(policies, []byte("Path: "+filepath.Join(dir, "policy.xml"))) {
		return errors.New("raster processor could not load the media policy")
	}
	formats, err := rasterCommand(ctx, path, dir, "-list", "format").Output()
	if err != nil {
		return errors.New("raster processor could not list its encoders")
	}
	supported := make(map[string]bool, len(rasterFormats))
	for line := range strings.SplitSeq(string(formats), "\n") {
		columns := strings.Fields(line)
		if len(columns) >= 2 {
			for _, column := range columns[1:min(3, len(columns))] {
				if strings.HasPrefix(column, "rw") {
					supported[strings.TrimSuffix(columns[0], "*")] = true
				}
			}
		}
	}
	for _, format := range rasterFormats {
		if !supported[format] {
			return fmt.Errorf("raster processor cannot read and write %s", format)
		}
	}
	return nil
}

func supportedImageMagickVersion(output string) bool {
	firstLine, _, _ := strings.Cut(output, "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(firstLine), "Version: ImageMagick ")
	if !ok {
		return false
	}
	ver, _, _ := strings.Cut(rest, " ")
	ver, _, _ = strings.Cut(ver, "-")
	parts := strings.Split(ver, ".")
	if len(parts) < 2 {
		return false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return err1 == nil && err2 == nil && (major > 7 || (major == 7 && minor >= 1))
}

func prepareRaster(ctx context.Context, tool string, staged io.Reader, size int64, digest [sha256.Size]byte, mime string) (publication, error) {
	format := rasterFormats[mime]
	if format == "" {
		return publication{}, errInvalidMedia
	}
	body, err := readStaged(staged, size, digest)
	if err != nil {
		return publication{}, err
	}
	if !isRasterType(body, mime) {
		return publication{}, errInvalidMedia
	}
	dir, err := rasterDirectory()
	if err != nil {
		return publication{}, err
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, body, 0o600); err != nil {
		return publication{}, fmt.Errorf("write raster snapshot: %w", err)
	}
	decodeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := rasterCommand(decodeCtx, tool, dir, "-regard-warnings", format+":"+source, "-auto-orient", "-strip",
		"-define", "heic:speed=8", "-quality", "85", format+":-")
	var encoded boundedRaster
	cmd.Stdout = &encoded
	err = cmd.Run()
	if ctx.Err() != nil {
		return publication{}, ctx.Err()
	}
	var exit *exec.ExitError
	if decodeCtx.Err() != nil || encoded.overflow || errors.As(err, &exit) {
		return publication{}, errInvalidMedia
	}
	if err != nil {
		return publication{}, fmt.Errorf("run raster processor: %w", err)
	}
	if !isRasterType(encoded.body.Bytes(), mime) {
		return publication{}, errInvalidMedia
	}
	return publication{body: encoded.body.Bytes(), contentType: mime}, nil
}

func rasterDirectory() (string, error) {
	dir, err := os.MkdirTemp("", "merqa-staged-raster-")
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(filepath.Join(canonical, "source"))); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	policy := bytes.ReplaceAll(rasterPolicy, []byte("{{SOURCE}}"), escaped.Bytes())
	if err := os.WriteFile(filepath.Join(dir, "policy.xml"), policy, 0o600); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return canonical, nil
}

func rasterCommand(ctx context.Context, tool, dir string, arguments ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tool, arguments...)
	cmd.Dir = dir
	cmd.Env = []string{"LC_ALL=C", "HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "TMPDIR=" + dir, "MAGICK_CONFIGURE_PATH=" + dir}
	return cmd
}

func isRasterType(body []byte, mime string) bool {
	if mime != "image/avif" {
		return http.DetectContentType(body) == mime
	}
	if len(body) < 16 || string(body[4:8]) != "ftyp" {
		return false
	}
	boxLength := int(binary.BigEndian.Uint32(body))
	if boxLength < 16 || boxLength > min(len(body), 4096) || boxLength%4 != 0 {
		return false
	}
	for offset := 8; offset < boxLength; offset += 4 {
		if offset != 12 && (string(body[offset:offset+4]) == "avif" || string(body[offset:offset+4]) == "avis") {
			return true
		}
	}
	return false
}

type boundedRaster struct {
	body     bytes.Buffer
	overflow bool
}

func (b *boundedRaster) Write(data []byte) (int, error) {
	if int64(b.body.Len()+len(data)) > merchantmedia.MaxUploadBytes {
		b.overflow = true
		return 0, errInvalidMedia
	}
	return b.body.Write(data)
}
