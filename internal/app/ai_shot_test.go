package app

import (
	"context"
	"image"
	"strings"
	"testing"

	"netease-music-mygo/internal/ocr"
)

// A tall screenshot is read in overlapping tiles the system can take, the
// whole of it covered.
func TestShotTiles(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1080, 5000))
	tiles := shotTiles(img)
	if len(tiles) != 4 {
		t.Fatalf("%d tiles", len(tiles))
	}
	for i, tile := range tiles {
		b := tile.Bounds()
		if b.Dy() > shotTile || b.Dx() != 1080 {
			t.Errorf("tile %d is %v", i, b)
		}
		if i > 0 && b.Min.Y >= tiles[i-1].Bounds().Max.Y {
			t.Errorf("tile %d leaves a gap", i)
		}
	}
	if tiles[3].Bounds().Max.Y != 5000 {
		t.Error("the foot isn't read")
	}
	if n := len(shotTiles(image.NewRGBA(image.Rect(0, 0, 100, 100)))); n != 1 {
		t.Errorf("a small one in %d tiles", n)
	}
	if !isImagePath(`C:\a\歌单.PNG`) || isImagePath("a.flac") {
		t.Error("pictures aren't told from songs")
	}
}

// What the system reads of a screenshot is its text, line by line.
func TestReadShots(t *testing.T) {
	if err := ocr.Available(); err != nil {
		t.Skip("no system OCR here:", err)
	}
	text, pictures, err := readShots(context.Background(), []string{"../ocr/testdata/chinese.png"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pictures) > 0 || strings.TrimSpace(text) == "" {
		t.Fatalf("read %q, %d pictures", text, len(pictures))
	}
	t.Log(text)
}
