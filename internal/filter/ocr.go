package filter

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed ocr_helper.py
var ocrHelper string

// rapidOCR talks to ocr_helper.py, run by a Python that can import rapidocr.
type rapidOCR struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *json.Decoder
}

// StartRapidOCR starts the OCR helper. It returns an OCRUnavailableError
// when no Python is found or rapidocr cannot be imported.
func StartRapidOCR() (OCR, error) {
	python, err := findPython()
	if err != nil {
		return nil, &OCRUnavailableError{Reason: err.Error()}
	}
	cmd := exec.Command(python, "-c", ocrHelper)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting OCR helper with %s: %w", python, err)
	}
	o := &rapidOCR{cmd: cmd, in: in, out: json.NewDecoder(stdout)}
	var hello struct {
		Ready       bool   `json:"ready"`
		Unavailable string `json:"unavailable"`
	}
	if err := o.out.Decode(&hello); err != nil {
		return nil, errors.Join(fmt.Errorf("starting OCR helper with %s: %w", python, err), o.Close())
	}
	if hello.Unavailable != "" {
		return nil, errors.Join(&OCRUnavailableError{Reason: hello.Unavailable}, o.Close())
	}
	return o, nil
}

func (o *rapidOCR) Read(image []byte) ([]OCRLine, error) {
	req := map[string]string{"image": base64.StdEncoding.EncodeToString(image)}
	if err := json.NewEncoder(o.in).Encode(req); err != nil {
		return nil, fmt.Errorf("OCR helper: %w", err)
	}
	var resp struct {
		Lines []OCRLine `json:"lines"`
	}
	if err := o.out.Decode(&resp); err != nil {
		return nil, fmt.Errorf("OCR helper: %w", err)
	}
	return resp.Lines, nil
}

func (o *rapidOCR) Close() error {
	if err := o.in.Close(); err != nil {
		return err
	}
	return o.cmd.Wait()
}

// findPython prefers the Python next to the nblibram executable, which is
// the one of its virtual environment when installed with pip.
func findPython() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	for _, name := range []string{"python3", "python", "python.exe"} {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no python3 next to nblibram or in PATH")
}
