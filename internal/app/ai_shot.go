package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"netease-music-mygo/internal/ocr"
)

// Screenshots of a playlist made into one (#417): dropped on the window or
// chosen in the panel, their text read on this computer, and only the text
// sent to the AI; where the system reads none, the pictures themselves.

// isImagePath reports whether path is a picture a screenshot may be.
func isImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

// shotTile is how tall a part of a screenshot is read at once: a long one,
// as a phone's of a whole playlist, is taller than the system reads.
const (
	shotTile    = 1600
	shotOverlap = 80 // a line cut in two is read whole in one of them
)

// shotTiles parts img into tiles the system can read, top to bottom.
func shotTiles(img image.Image) []image.Image {
	b := img.Bounds()
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok || b.Dy() <= shotTile {
		return []image.Image{img}
	}
	var tiles []image.Image
	for y := b.Min.Y; y < b.Max.Y; y += shotTile - shotOverlap {
		tiles = append(tiles, sub.SubImage(image.Rect(b.Min.X, y, b.Max.X, min(y+shotTile, b.Max.Y))))
		if y+shotTile >= b.Max.Y {
			break
		}
	}
	return tiles
}

// readShots reads the text of the screenshots at paths, line by line, a
// line read twice where tiles overlap kept once. errNoOCR says the system
// reads none: the pictures are sent instead.
func readShots(ctx context.Context, paths []string) (text string, pictures [][]byte, err error) {
	var lines []string
	noOCR := ocr.Available() != nil
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", nil, err
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			return "", nil, errors.New("读不了图片：" + filepath.Base(path))
		}
		if noOCR {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				return "", nil, err
			}
			pictures = append(pictures, buf.Bytes())
			continue
		}
		last := ""
		for _, tile := range shotTiles(img) {
			res, err := ocr.Recognize(ctx, tile)
			if err != nil {
				return "", nil, err
			}
			for _, l := range res.Lines {
				if t := strings.TrimSpace(l.Text); t != "" && t != last {
					lines, last = append(lines, t), t
				}
			}
		}
	}
	return strings.Join(lines, "\n"), pictures, nil
}

// importShots makes the songs in the screenshots at paths a list.
func (a *app) importShots(paths []string) {
	a.openAIList(aiListPaste, "")
	l := &a.ai.list
	l.busy, l.stage, l.shots = true, "正在识别截图里的文字", true
	gen := l.gen
	ctx, cancel := context.WithTimeout(context.Background(), aiListTimeout)
	l.cancel = cancel
	go func() {
		text, pictures, err := readShots(ctx, paths)
		a.post(func() {
			if l.gen != gen {
				return
			}
			l.busy, l.cancel = false, nil
			switch {
			case err != nil:
				l.err = "截图没读成：" + err.Error()
			case len(pictures) > 0:
				l.pictures = pictures
				a.findPasted()
			case strings.TrimSpace(text) == "":
				l.err = "截图里没认出文字"
			default:
				l.text = text
				a.findPasted()
			}
		})
	}()
}

// pickShots asks for screenshots to import.
func (a *app) pickShots() {
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "选择歌单截图", Multiple: true,
			Filters: []mygo.FileFilter{{Name: "图片", Extensions: []string{"png", "jpg", "jpeg", "webp"}}}})
		if err != nil || len(paths) == 0 {
			return
		}
		a.post(func() { a.importShots(paths) })
	}()
}
