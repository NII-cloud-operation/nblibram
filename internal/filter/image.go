package filter

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"unicode/utf8"
)

// OCRLine is one line of text read from an image, with the box of each rune
// of Text as [left, top, right, bottom]; a rune the OCR gives no box, such
// as a space, has nil.
type OCRLine struct {
	Text  string        `json:"text"`
	Boxes []*[4]float64 `json:"boxes"`
}

type OCR interface {
	Read(image []byte) ([]OCRLine, error)
	Close() error
}

// OCRUnavailableError says no OCR engine can be started on this machine.
type OCRUnavailableError struct {
	Reason string
}

func (e *OCRUnavailableError) Error() string {
	return "OCR unavailable: " + e.Reason
}

// ImageRedactor blacks out the images of a notebook, entirely or where the
// text an OCR reads in them is masked by the Sanitizer, and writes what it
// did with each image to report. Without an OCR, images are left as they are.
type ImageRedactor struct {
	sanitizer   *Sanitizer
	blackout    bool
	startOCR    func() (OCR, error)
	ocr         OCR
	unavailable bool
	report      io.Writer
}

func NewImageRedactor(sanitizer *Sanitizer, blackout bool, startOCR func() (OCR, error), report io.Writer) *ImageRedactor {
	return &ImageRedactor{sanitizer: sanitizer, blackout: blackout, startOCR: startOCR, report: report}
}

// boxPadding widens each masked box by this share of its height, so that
// glyph edges outside the box the OCR gives are painted too.
const boxPadding = 0.15

// Redact returns the base64 data of the image at where, blacked out.
func (r *ImageRedactor) Redact(where, mime, data string) (string, error) {
	if mime != "image/png" && mime != "image/jpeg" {
		if r.blackout {
			return "", fmt.Errorf("%s: cannot black out %s", where, mime)
		}
		r.reportf("%s %s: left as is (unsupported format)\n", where, mime)
		return data, nil
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", where, mime, err)
	}
	if r.blackout {
		img, err := decodeImage(mime, raw)
		if err != nil {
			return "", fmt.Errorf("%s %s: %w", where, mime, err)
		}
		r.reportf("%s %s: blacked out entirely\n", where, mime)
		return encodeImage(mime, blacken(img, []image.Rectangle{img.Bounds()}))
	}

	ocr, err := r.ensureOCR()
	if err != nil {
		return "", err
	}
	if ocr == nil {
		r.reportf("%s %s: left as is (no OCR)\n", where, mime)
		return data, nil
	}
	lines, err := ocr.Read(raw)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", where, mime, err)
	}
	var rects []image.Rectangle
	var shown []string
	for _, line := range lines {
		if len(line.Boxes) != utf8.RuneCountInString(line.Text) {
			return "", fmt.Errorf("%s %s: OCR gave %d boxes for %d characters of %q",
				where, mime, len(line.Boxes), utf8.RuneCountInString(line.Text), line.Text)
		}
		matches := r.sanitizer.Find(line.Text)
		for _, m := range matches {
			if rect, ok := matchRect(line, m); ok {
				rects = append(rects, rect)
			}
		}
		shown = append(shown, replaceMatches(line.Text, matches))
	}
	r.reportf("%s %s: %d region(s) blacked out, %d line(s) read\n", where, mime, len(rects), len(lines))
	for _, s := range shown {
		r.reportf("  | %s\n", s)
	}
	if len(rects) == 0 {
		return data, nil
	}
	img, err := decodeImage(mime, raw)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", where, mime, err)
	}
	return encodeImage(mime, blacken(img, rects))
}

// Close stops the OCR, if one was started.
func (r *ImageRedactor) Close() error {
	if r.ocr == nil {
		return nil
	}
	return r.ocr.Close()
}

func (r *ImageRedactor) ensureOCR() (OCR, error) {
	if r.ocr != nil || r.unavailable {
		return r.ocr, nil
	}
	ocr, err := r.startOCR()
	var unavailable *OCRUnavailableError
	if errors.As(err, &unavailable) {
		r.unavailable = true
		r.reportf("%v; images are left as they are\n", err)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.ocr = ocr
	return ocr, nil
}

func (r *ImageRedactor) reportf(format string, args ...any) {
	fmt.Fprintf(r.report, "nblibram: "+format, args...)
}

// matchRect is the padded union of the boxes of the runes of m.
func matchRect(line OCRLine, m Match) (image.Rectangle, bool) {
	first := utf8.RuneCountInString(line.Text[:m.Start])
	last := first + utf8.RuneCountInString(line.Text[m.Start:m.End])
	var union *[4]float64
	for _, b := range line.Boxes[first:last] {
		if b == nil {
			continue
		}
		if union == nil {
			u := *b
			union = &u
			continue
		}
		union[0], union[1] = min(union[0], b[0]), min(union[1], b[1])
		union[2], union[3] = max(union[2], b[2]), max(union[3], b[3])
	}
	if union == nil {
		return image.Rectangle{}, false
	}
	pad := (union[3] - union[1]) * boxPadding
	return image.Rect(int(union[0]-pad), int(union[1]-pad), int(union[2]+pad+1), int(union[3]+pad+1)), true
}

func blacken(img image.Image, rects []image.Rectangle) image.Image {
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), img, img.Bounds().Min, draw.Src)
	black := image.NewUniform(color.Black)
	for _, r := range rects {
		draw.Draw(out, r.Add(img.Bounds().Min).Intersect(out.Bounds()), black, image.Point{}, draw.Src)
	}
	return out
}

func decodeImage(mime string, raw []byte) (image.Image, error) {
	if mime == "image/png" {
		return png.Decode(bytes.NewReader(raw))
	}
	return jpeg.Decode(bytes.NewReader(raw))
}

func encodeImage(mime string, img image.Image) (string, error) {
	var buf bytes.Buffer
	var err error
	if mime == "image/png" {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95})
	}
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
