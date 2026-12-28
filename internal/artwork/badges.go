package artwork

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Badges are drawn on the way out and never into the stored poster, so
// turning them off, or replacing a file with a better one, needs nothing to
// be put back.

var badgeFont = sync.OnceValues(func() (*opentype.Font, error) { return opentype.Parse(gobold.TTF) })

// badgeKey names a rendition with badges apart from the same poster without.
func badgeKey(key string, badges []string) string {
	if len(badges) == 0 {
		return key
	}
	return key + "-b" + Key(strings.Join(badges, "\n"))[:12]
}

// drawBadges puts a row of labels along the bottom left of a poster. The
// other corners belong to clients, which mark what has been watched at the
// top and how far along the very bottom edge.
func drawBadges(dst *image.RGBA, badges []string) error {
	parsed, err := badgeFont()
	if err != nil {
		return fmt.Errorf("read the badge font: %w", err)
	}
	width := float64(dst.Bounds().Dx())
	height := math.Round(width * 0.085)
	if height < 8 {
		// Nothing legible fits.
		return nil
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: height * 0.62, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return fmt.Errorf("size the badge font: %w", err)
	}
	defer face.Close()

	margin, padding, gap := width*0.04, height*0.34, height*0.22
	left := margin
	top := float64(dst.Bounds().Dy()) - margin - height
	capHeight := float64(face.Metrics().CapHeight) / 64
	for _, badge := range badges {
		text := float64(font.MeasureString(face, badge)) / 64
		across := text + 2*padding
		if left+across > width-margin {
			break
		}
		roundedRect(dst, left, top, across, height, height*0.24, color.NRGBA{A: 200})
		(&font.Drawer{
			Dst: dst, Src: image.White, Face: face,
			Dot: fixed.Point26_6{
				X: fixed.Int26_6((left + padding) * 64),
				Y: fixed.Int26_6((top + (height+capHeight)/2) * 64),
			},
		}).DrawString(badge)
		left += across + gap
	}
	return nil
}

func roundedRect(dst *image.RGBA, x, y, w, h, r float64, fill color.Color) {
	bounds := dst.Bounds()
	raster := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
	at := func(px, py float64) (float32, float32) { return float32(px), float32(py) }
	corner := func(cx, cy, ex, ey float64) {
		ax, ay := at(cx, cy)
		bx, by := at(ex, ey)
		raster.QuadTo(ax, ay, bx, by)
	}
	raster.MoveTo(at(x+r, y))
	raster.LineTo(at(x+w-r, y))
	corner(x+w, y, x+w, y+r)
	raster.LineTo(at(x+w, y+h-r))
	corner(x+w, y+h, x+w-r, y+h)
	raster.LineTo(at(x+r, y+h))
	corner(x, y+h, x, y+h-r)
	raster.LineTo(at(x, y+r))
	corner(x, y, x+r, y)
	raster.ClosePath()
	raster.DrawOp = draw.Over
	raster.Draw(dst, bounds, image.NewUniform(fill), image.Point{})
}
