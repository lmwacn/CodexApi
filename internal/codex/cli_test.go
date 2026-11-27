package codex

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/lmwacn/CodexApi/internal/imagegen"
)

func TestCountGeneratedImagesWhenTooManyAreReturned(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.png", "b.png"} {
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 1, 1)))
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	delivered := 0
	generated, err := collectGeneratedPNGs(dir, 1, func(imagegen.Image) error {
		delivered++
		return nil
	})
	if err == nil || generated != 2 || delivered != 0 {
		t.Fatalf("expected two generated and zero delivered: %d %d %v", generated, delivered, err)
	}
}
