package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

var jpegTransforms = [9][]string{
	2: {"-flip", "horizontal"}, 3: {"-rotate", "180"}, 4: {"-flip", "vertical"},
	5: {"-transpose"}, 6: {"-rotate", "90"}, 7: {"-transverse"}, 8: {"-rotate", "270"},
}

// libjpeg normally reports only the first warning. Trace level three is
// essential: padding before APP0 must not hide a later premature end of scan.
// Keep diagnostics private and bounded even for files with many markers.
type jpegDiagnostics struct {
	log      bytes.Buffer
	overflow bool
}

func (d *jpegDiagnostics) Write(p []byte) (int, error) {
	if d.log.Len()+len(p) > 256<<10 {
		d.overflow = true
	}
	if !d.overflow {
		d.log.Write(p)
	}
	return len(p), nil
}

func (d *jpegDiagnostics) benign() bool {
	if d.overflow {
		return false
	}
	benign := false
	for line := range strings.SplitSeq(d.log.String(), "\n") {
		switch {
		case strings.HasPrefix(line, "Corrupt JPEG data: ") && strings.Contains(line, " extraneous bytes before marker "),
			strings.HasPrefix(line, "Warning: unknown JFIF revision number "),
			strings.HasPrefix(line, "Warning: thumbnail image size does not match data length "),
			strings.HasPrefix(line, "Unknown Adobe color transform code "),
			line == "Corrupt JPEG data: bad ICC marker":
			benign = true
		case strings.HasPrefix(line, "Corrupt JPEG data:"), strings.HasPrefix(line, "Premature end"),
			strings.HasPrefix(line, "Inconsistent progression"), strings.HasPrefix(line, "Invalid SOS"), strings.HasPrefix(line, "Warning:"):
			return false
		}
	}
	return benign
}

var errTransform = errors.New("JPEG transform requires a pixel pass")

func jpegCoefficients(ctx context.Context, src io.Reader, dst io.Writer, dir string, orientation int) error {
	args := []string{"-verbose", "-verbose", "-verbose", "-copy", "none", "-maxmemory", "172m", "-optimize"}
	if orientation != 1 {
		args = append(args, "-perfect")
		args = append(args, jpegTransforms[orientation]...)
	}
	var diag jpegDiagnostics
	cmd := exec.CommandContext(ctx, "jpegtran", args...)
	cmd.Env = []string{"TMPDIR=" + dir, "LC_ALL=C"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = src, dst, &diag
	err := cmd.Run()
	if err == nil {
		return nil
	}
	var status *exec.ExitError
	if errors.As(err, &status) {
		if status.ExitCode() == 2 && diag.benign() {
			return nil
		}
		if orientation != 1 && status.ExitCode() == 1 && (bytes.Contains(diag.log.Bytes(), []byte("transformation is not perfect")) || bytes.Contains(diag.log.Bytes(), []byte("Backing store not supported"))) {
			return errTransform
		}
	}
	return errInvalidFile
}

// Incomplete edge blocks cannot always be flipped losslessly. Also, two
// coefficient arrays may not fit. In either case emit a clean sequential
// JPEG first, then rotate via the disk cache without cropping any pixels.
func transformJPEG(ctx context.Context, src io.ReadSeeker, dst *boundedImage, dir string, orientation int) error {
	err := jpegCoefficients(ctx, src, dst, dir, orientation)
	if err != errTransform {
		return err
	}
	if dst.size != 0 {
		return errInvalidFile
	}
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	base, err := os.CreateTemp(dir, "baseline-*")
	if err != nil {
		return err
	}
	defer base.Close()
	if err = jpegCoefficients(ctx, src, &boundedImage{dst: base}, dir, 1); err != nil {
		return err
	}
	if _, err = base.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return convertRaster(ctx, base, dst, "image/jpeg", dir, orientation)
}
