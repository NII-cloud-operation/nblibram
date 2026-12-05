package filter

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

type fakeOCR struct {
	lines []OCRLine
	reads int
}

func (f *fakeOCR) Read([]byte) ([]OCRLine, error) {
	f.reads++
	return f.lines, nil
}

func (f *fakeOCR) Close() error { return nil }

func whitePNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.White)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func decodePNG(t *testing.T, data string) image.Image {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func isBlack(img image.Image, x, y int) bool {
	r, g, b, _ := img.At(x, y).RGBA()
	return r == 0 && g == 0 && b == 0
}

// line lays text out with one 10px-wide box per rune on y 20..30, no box for spaces.
func line(text string) OCRLine {
	var boxes []*[4]float64
	x := 0.0
	for _, c := range text {
		if c == ' ' {
			boxes = append(boxes, nil)
		} else {
			boxes = append(boxes, &[4]float64{x, 20, x + 10, 30})
		}
		x += 10
	}
	return OCRLine{Text: text, Boxes: boxes}
}

func startFake(ocr OCR) func() (OCR, error) {
	return func() (OCR, error) { return ocr, nil }
}

func TestRedactImageMasksDetectedText(t *testing.T) {
	var report bytes.Buffer
	ocr := &fakeOCR{lines: []OCRLine{line("host 203.0.113.5 ok")}}
	r := NewImageRedactor(newTestSanitizer(t), false, startFake(ocr), &report)

	out, err := r.Redact("cell 0 output 0", "image/png", whitePNG(t, 220, 50))
	if err != nil {
		t.Fatal(err)
	}
	img := decodePNG(t, out)
	// "203.0.113.5" spans runes 5..16, i.e. x 50..160.
	if !isBlack(img, 55, 25) || !isBlack(img, 155, 25) {
		t.Error("SECURITY: detected text was not blacked out")
	}
	if isBlack(img, 20, 25) || isBlack(img, 185, 25) {
		t.Error("text outside the match was blacked out")
	}
	got := report.String()
	if !strings.Contains(got, "cell 0 output 0 image/png: 1 region(s) blacked out") || !strings.Contains(got, "| host [ipv4-address_1] ok") {
		t.Errorf("unexpected report: %q", got)
	}
	if strings.Contains(got, "203.0.113.5") {
		t.Errorf("SECURITY: report leaks the masked text: %q", got)
	}
}

func TestRedactImageWithoutMatchesKeepsData(t *testing.T) {
	var report bytes.Buffer
	ocr := &fakeOCR{lines: []OCRLine{line("hello world")}}
	r := NewImageRedactor(newTestSanitizer(t), false, startFake(ocr), &report)
	in := whitePNG(t, 120, 40)
	out, err := r.Redact("cell 0 output 0", "image/png", in)
	if err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Error("image without matches was re-encoded")
	}
	if !strings.Contains(report.String(), "| hello world") {
		t.Errorf("OCR text not reported: %q", report.String())
	}
}

func TestRedactImageBlackout(t *testing.T) {
	var report bytes.Buffer
	start := func() (OCR, error) {
		t.Fatal("blackout must not start OCR")
		return nil, nil
	}
	r := NewImageRedactor(newTestSanitizer(t), true, start, &report)
	out, err := r.Redact("cell 1 attachment a.png", "image/png", whitePNG(t, 30, 20))
	if err != nil {
		t.Fatal(err)
	}
	img := decodePNG(t, out)
	for y := 0; y < 20; y++ {
		for x := 0; x < 30; x++ {
			if !isBlack(img, x, y) {
				t.Fatalf("SECURITY: pixel (%d,%d) not blacked out", x, y)
			}
		}
	}
	if !strings.Contains(report.String(), "cell 1 attachment a.png image/png: blacked out entirely") {
		t.Errorf("unexpected report: %q", report.String())
	}
}

func TestRedactImageOCRUnavailableLeavesImages(t *testing.T) {
	var report bytes.Buffer
	starts := 0
	start := func() (OCR, error) {
		starts++
		return nil, &OCRUnavailableError{Reason: "no rapidocr"}
	}
	r := NewImageRedactor(newTestSanitizer(t), false, start, &report)
	in := whitePNG(t, 10, 10)
	for i := 0; i < 2; i++ {
		out, err := r.Redact("cell 0 output 0", "image/png", in)
		if err != nil {
			t.Fatal(err)
		}
		if out != in {
			t.Error("image changed without OCR")
		}
	}
	if starts != 1 {
		t.Errorf("OCR start attempted %d times", starts)
	}
	got := report.String()
	if strings.Count(got, "OCR unavailable: no rapidocr") != 1 || strings.Count(got, "left as is (no OCR)") != 2 {
		t.Errorf("unexpected report: %q", got)
	}
}

func TestRedactImageUnsupportedFormat(t *testing.T) {
	var report bytes.Buffer
	r := NewImageRedactor(newTestSanitizer(t), false, startFake(&fakeOCR{}), &report)
	if out, err := r.Redact("cell 0 output 0", "image/webp", "AAAA"); err != nil || out != "AAAA" {
		t.Errorf("unsupported image should be left as is: %q %v", out, err)
	}
	blackout := NewImageRedactor(newTestSanitizer(t), true, startFake(&fakeOCR{}), &report)
	if _, err := blackout.Redact("cell 0 output 0", "image/webp", "AAAA"); err == nil {
		t.Error("SECURITY: blackout must fail on an image it cannot black out")
	}
}

func TestRedactImageBoxMismatch(t *testing.T) {
	var report bytes.Buffer
	ocr := &fakeOCR{lines: []OCRLine{{Text: "abc", Boxes: []*[4]float64{{0, 0, 1, 1}}}}}
	r := NewImageRedactor(newTestSanitizer(t), false, startFake(ocr), &report)
	if _, err := r.Redact("cell 0 output 0", "image/png", whitePNG(t, 10, 10)); err == nil {
		t.Error("expected error for boxes not matching the text")
	}
}

func TestFilterRunBlackoutImages(t *testing.T) {
	png := whitePNG(t, 8, 8)
	nbJSON := `{"cells":[{"cell_type":"markdown","metadata":{},"source":["![a](attachment:a.png)"],` +
		`"attachments":{"a.png":{"image/png":"` + png + `"}}},` +
		`{"cell_type":"code","metadata":{},"source":["plot()"],"outputs":[{"output_type":"display_data","metadata":{},` +
		`"data":{"image/png":"` + png + `","text/plain":"<Figure>"}}]}],"nbformat":4,"nbformat_minor":5}`
	old := os.Stdin
	r, w, _ := os.Pipe()
	w.WriteString(nbJSON)
	w.Close()
	os.Stdin = r
	defer func() { os.Stdin = old }()

	out := captureStdout(t, func() {
		if err := Run([]string{"--blackout-images"}); err != nil {
			t.Fatal(err)
		}
	})
	var nb struct {
		Cells []struct {
			Attachments map[string]map[string]string `json:"attachments"`
			Outputs     []struct {
				Data map[string]string `json:"data"`
			} `json:"outputs"`
		} `json:"cells"`
	}
	if err := json.Unmarshal([]byte(out), &nb); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{nb.Cells[0].Attachments["a.png"]["image/png"], nb.Cells[1].Outputs[0].Data["image/png"]} {
		if !isBlack(decodePNG(t, data), 4, 4) {
			t.Error("SECURITY: image was not blacked out")
		}
	}
}
