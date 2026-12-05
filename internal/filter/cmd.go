package filter

import (
	"errors"
	"flag"
	"fmt"
	"os"

	nb "github.com/nii-cloud/nblibram/internal/notebook"
)

func Run(args []string) (err error) {
	fs := flag.NewFlagSet("filter", flag.ExitOnError)
	file := fs.String("file", "", "path to .ipynb (defaults to stdin)")
	inPlace := fs.Bool("i", false, "modify file in place")
	var patterns nb.MultiFlag
	fs.Var(&patterns, "pattern", "regexp to mask as [paramN_M], N being its position among --pattern (repeatable)")
	blackout := fs.Bool("blackout-images", false, "black out every image entirely instead of the text OCR finds in it")
	if err := fs.Parse(args); err != nil {
		return err
	}

	sanitizer, err := LoadDefault(false)
	if err != nil {
		return err
	}
	if err := sanitizer.AddPatterns(patterns); err != nil {
		return err
	}

	notebook, err := nb.Read(*file)
	if err != nil {
		return err
	}

	sanitize := sanitizer.Sanitize
	images := NewImageRedactor(sanitizer, *blackout, StartRapidOCR, os.Stderr)
	defer func() { err = errors.Join(err, images.Close()) }()

	// Sanitize each cell's raw JSON
	for i, raw := range notebook.CellsRaw {
		image := func(where, mime, data string) (string, error) {
			return images.Redact(fmt.Sprintf("cell %d %s", i, where), mime, data)
		}
		notebook.CellsRaw[i], err = nb.SanitizeCellRaw(raw, sanitize, image)
		if err != nil {
			return err
		}
	}

	// Sanitize notebook-level metadata
	notebook.SanitizeRawTopField("metadata", sanitize)

	return notebook.Write(*file, *inPlace)
}
