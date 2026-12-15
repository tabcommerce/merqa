// Convert the bundled photographs at release time. The trial can then
// import them with the standard Go JPEG path, without a system codec.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

func main() {
	root := os.Args[1]
	manifest := filepath.Join(root, "store.json")
	content, err := os.ReadFile(manifest)
	if err != nil {
		panic(err)
	}
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".webp" {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		photo, err := webp.Decode(in)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		w, h := photo.Bounds().Dx(), photo.Bounds().Dy()
		if max(w, h) > 1000 {
			large := max(w, h)
			resized := image.NewRGBA(image.Rect(0, 0, w*1000/large, h*1000/large))
			draw.CatmullRom.Scale(resized, resized.Bounds(), photo, photo.Bounds(), draw.Src, nil)
			photo = resized
		}
		out, err := os.Create(path[:len(path)-5] + ".jpg")
		if err != nil {
			return err
		}
		defer out.Close()
		if err = jpeg.Encode(out, photo, &jpeg.Options{Quality: 90}); err != nil {
			return err
		}
		return os.Remove(path)
	})
	if err != nil {
		panic(err)
	}
	if err = os.WriteFile(manifest, bytes.ReplaceAll(content, []byte(".webp"), []byte(".jpg")), 0644); err != nil {
		panic(err)
	}
}
