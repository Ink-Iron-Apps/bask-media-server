package artwork_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/artwork"
)

func TestBadgesAreDrawnOnTheWayOutAndNotIntoThePoster(t *testing.T) {
	poster := image.NewRGBA(image.Rect(0, 0, 400, 600))
	draw.Draw(poster, poster.Bounds(), image.NewUniform(color.RGBA{R: 200, A: 255}), image.Point{}, draw.Src)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, poster, nil); err != nil {
		t.Fatal(err)
	}
	cache, err := artwork.New(t.TempDir(), 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	key, err := cache.Store(encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}

	// How much of the bottom left corner is no longer the poster's red.
	covered := func(width int, badges ...string) int {
		t.Helper()
		file, err := cache.OpenBadged(context.Background(), key, width, 0, badges)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		got, err := jpeg.Decode(file)
		if err != nil {
			t.Fatal(err)
		}
		if want := width; want > 0 && got.Bounds().Dx() != want {
			t.Fatalf("width = %d, want %d", got.Bounds().Dx(), want)
		}
		count := 0
		for y := got.Bounds().Dy() * 4 / 5; y < got.Bounds().Dy(); y++ {
			for x := range got.Bounds().Dx() {
				if r, _, _, _ := got.At(x, y).RGBA(); r>>8 < 120 {
					count++
				}
			}
		}
		return count
	}

	if n := covered(200); n != 0 {
		t.Errorf("a poster with no badges has %d dark pixels", n)
	}
	one, two := covered(200, "4K"), covered(200, "4K", "HDR")
	if one == 0 || two <= one {
		t.Errorf("one badge covered %d pixels and two %d", one, two)
	}
	// As stored has no size to scale to, and badges all the same.
	if covered(0, "4K") == 0 {
		t.Error("the poster at its own size has no badge")
	}
	if n := covered(200); n != 0 {
		t.Errorf("the plain poster changed: %d dark pixels", n)
	}
	if path := os.Getenv("BADGE_SAMPLE"); path != "" {
		file, _ := cache.OpenBadged(context.Background(), key, 400, 0, []string{"4K", "HDR", "Atmos"})
		defer file.Close()
		var out bytes.Buffer
		out.ReadFrom(file)
		os.WriteFile(path, out.Bytes(), 0o644)
	}
}
