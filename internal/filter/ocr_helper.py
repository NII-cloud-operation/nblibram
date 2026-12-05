"""OCR helper run by nblibram: reads {"image": base64} lines from stdin and
answers each with {"lines": [{"text", "boxes"}]}, one box per character of
text (null for spaces). The first line it writes says whether RapidOCR is
importable: {"ready": true} or {"unavailable": reason}."""
import sys

# Run with -c: do not import modules from the current directory.
if sys.path and sys.path[0] == "":
    del sys.path[0]

import base64
import json


def emit(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()


try:
    import numpy
    from rapidocr import RapidOCR

    engine = RapidOCR(params={"Global.log_level": "error"})
    # RapidOCR imports its inference engine on first use: run it once so a
    # missing onnxruntime shows here rather than on the first image.
    engine(numpy.zeros((32, 32, 3), dtype=numpy.uint8))
except ImportError as e:
    emit({"unavailable": f"{sys.executable}: {e}"})
    sys.exit(0)

emit({"ready": True})


def char_boxes(words):
    """Boxes of the non-space characters, splitting a multi-character word evenly."""
    boxes = []
    for word, _score, poly in words:
        xs, ys = [p[0] for p in poly], [p[1] for p in poly]
        left, top, right, bottom = min(xs), min(ys), max(xs), max(ys)
        width = (right - left) / len(word)
        boxes += [[left + i * width, top, left + (i + 1) * width, bottom] for i in range(len(word))]
    return boxes


for request in sys.stdin:
    result = engine(base64.b64decode(json.loads(request)["image"]), return_word_box=True)
    lines = []
    for text, words in zip(result.txts or (), result.word_results or (), strict=True):
        boxes = char_boxes(words)
        if len(boxes) != sum(not c.isspace() for c in text):
            raise ValueError(f"word boxes do not match the characters of {text!r}")
        it = iter(boxes)
        lines.append({"text": text, "boxes": [None if c.isspace() else next(it) for c in text]})
    emit({"lines": lines})
