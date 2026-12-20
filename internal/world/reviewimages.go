// internal/world/reviewimages.go
//
// A review page made of pictures, for file_review: one section per picture,
// each marked data-item so the Review page gives it its own pass / needs fix
// verdict and note (review_frame.go). The pictures are embedded as data URIs
// (the review frame allows no network). A picture too big for the 3 MB page is
// shrunk to at most reviewImageSide pixels a side and sent as JPEG on white;
// the file itself is never changed and its path is shown under the picture.
package world

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // decoders for image.Decode
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	reviewImagesMax    = 6
	reviewImageFileMax = 40 << 20
	reviewImageSide    = 1280
	// a picture at most this big is embedded as it is
	reviewImageKeep = 400 << 10
)

// ImageReviewPage builds the page for images (absolute paths).
func ImageReviewPage(title, summary string, images []string) ([]byte, error) {
	if len(images) == 0 || len(images) > reviewImagesMax {
		return nil, fmt.Errorf("1 to %d pictures per review", reviewImagesMax)
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="th"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">`)
	b.WriteString(`<style>body{font:16px/1.5 system-ui,sans-serif;margin:16px;color:#3b2a1e;background:#fffaf2}h1{font-size:20px}h2{font-size:17px;margin:0 0 8px}` +
		`section{background:#fff;border-radius:16px;padding:12px;margin:16px 0;box-shadow:0 1px 4px #0001}` +
		`img{display:block;max-width:100%;height:auto;margin:auto;border-radius:12px;background:repeating-conic-gradient(#eee 0 25%,#fff 0 50%) 0 0/20px 20px}` +
		`.path{font:12px ui-monospace,monospace;color:#7a6a5c;word-break:break-all;margin-top:6px}</style>`)
	fmt.Fprintf(&b, "<title>%s</title></head><body><h1>%s</h1>", html.EscapeString(title), html.EscapeString(title))
	if summary = strings.TrimSpace(summary); summary != "" {
		fmt.Fprintf(&b, "<p>%s</p>", html.EscapeString(summary))
	}
	for i, p := range images {
		uri, err := imageDataURI(p)
		if err != nil {
			return nil, err
		}
		label := fmt.Sprintf("ภาพ %d · %s", i+1, filepath.Base(p))
		fmt.Fprintf(&b, `<section data-item="%s"><h2>%s</h2><img alt="%s" src="%s"><div class="path">%s</div></section>`,
			html.EscapeString(label), html.EscapeString(label), html.EscapeString(filepath.Base(p)), uri, html.EscapeString(p))
	}
	b.WriteString("</body></html>")
	if b.Len() > reviewMaxHTML {
		return nil, fmt.Errorf("the pictures make a page over %d MB; file fewer at a time", reviewMaxHTML>>20)
	}
	return []byte(b.String()), nil
}

func imageDataURI(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s: give the absolute path", path)
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s: not a file this session can read", path)
	}
	if fi.Size() > reviewImageFileMax {
		return "", fmt.Errorf("%s: over %d MB", path, reviewImageFileMax>>20)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %v", path, err)
	}
	ctype := http.DetectContentType(raw)
	switch ctype {
	case "image/png", "image/jpeg", "image/gif":
	default:
		return "", fmt.Errorf("%s: a PNG, JPEG or GIF picture is needed (this is %s)", path, ctype)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("%s: the picture cannot be read: %v", path, err)
	}
	if len(raw) <= reviewImageKeep {
		return "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
	}
	small := shrink(img, reviewImageSide)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, small, &jpeg.Options{Quality: 85}); err != nil {
		return "", errors.New("could not make the preview of " + path)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// shrink scales img to fit side×side by averaging the source pixels under
// each new one, over white (JPEG has no transparency).
func shrink(img image.Image, side int) *image.RGBA {
	sb := img.Bounds()
	w, h := sb.Dx(), sb.Dy()
	nw, nh := w, h
	if w > side || h > side {
		if w >= h {
			nw, nh = side, max(1, h*side/w)
		} else {
			nw, nh = max(1, w*side/h), side
		}
	}
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	draw.Draw(src, src.Bounds(), img, sb.Min, draw.Over)
	if nw == w && nh == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			var r, g, b, n uint32
			for yy := y0; yy < y1; yy++ {
				o := src.PixOffset(x0, yy)
				for xx := x0; xx < x1; xx++ {
					r += uint32(src.Pix[o])
					g += uint32(src.Pix[o+1])
					b += uint32(src.Pix[o+2])
					o += 4
					n++
				}
			}
			d := dst.PixOffset(x, y)
			dst.Pix[d], dst.Pix[d+1], dst.Pix[d+2], dst.Pix[d+3] = uint8(r/n), uint8(g/n), uint8(b/n), 255
		}
	}
	return dst
}
