package filter

import (
	"flag"

	nb "github.com/nii-cloud/nblibram/internal/notebook"
)

func Run(args []string) error {
	fs := flag.NewFlagSet("filter", flag.ExitOnError)
	file := fs.String("file", "", "path to .ipynb (defaults to stdin)")
	inPlace := fs.Bool("i", false, "modify file in place")
	var patterns nb.MultiFlag
	fs.Var(&patterns, "pattern", "regexp to mask as [paramN_M], N being its position among --pattern (repeatable)")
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
	keepImage := func(_, _, data string) (string, error) { return data, nil }

	// Sanitize each cell's raw JSON
	for i, raw := range notebook.CellsRaw {
		notebook.CellsRaw[i], err = nb.SanitizeCellRaw(raw, sanitize, keepImage)
		if err != nil {
			return err
		}
	}

	// Sanitize notebook-level metadata
	notebook.SanitizeRawTopField("metadata", sanitize)

	return notebook.Write(*file, *inPlace)
}
