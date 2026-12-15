package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// trayIcon draws the tray icon: three lines that merge into one, on a
// transparent background. On macOS it is a template image, so the system
// colours it for light and dark menu bars.
func trayIcon(size int, c color.Color) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	w := s * 0.085 // stroke width
	join := [2]float64{s * 0.62, s * 0.5}
	for _, y := range []float64{0.2, 0.5, 0.8} {
		line(img, [2]float64{s * 0.12, s * y}, join, w, c)
	}
	line(img, join, [2]float64{s * 0.9, s * 0.5}, w*1.4, c)
	return encode(img)
}

// appIcon is the window and Windows tray icon: the same mark, white on a
// blue rounded square.
func appIcon(size int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	r := s * 0.22
	bg := color.NRGBA{0x25, 0x63, 0xeb, 0xff}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			dx := math.Max(0, math.Max(r-fx, fx-(s-r)))
			dy := math.Max(0, math.Max(r-fy, fy-(s-r)))
			if a := cover(r - math.Hypot(dx, dy)); a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{bg.R, bg.G, bg.B, uint8(a * 255)})
			}
		}
	}
	inner := trayIconImage(int(s*0.7), color.White)
	off := int(s * 0.15)
	for y := 0; y < inner.Bounds().Dy(); y++ {
		for x := 0; x < inner.Bounds().Dx(); x++ {
			p := inner.NRGBAAt(x, y)
			if p.A == 0 {
				continue
			}
			b := img.NRGBAAt(x+off, y+off)
			img.SetNRGBA(x+off, y+off, blend(b, p))
		}
	}
	return encode(img)
}

func trayIconImage(size int, c color.Color) *image.NRGBA {
	im, _ := png.Decode(bytes.NewReader(trayIcon(size, c)))
	return im.(*image.NRGBA)
}

// line draws an anti-aliased thick segment with round caps.
func line(img *image.NRGBA, a, b [2]float64, width float64, c color.Color) {
	cr, cg, cb, _ := c.RGBA()
	b0 := img.Bounds()
	for y := b0.Min.Y; y < b0.Max.Y; y++ {
		for x := b0.Min.X; x < b0.Max.X; x++ {
			d := distSeg(float64(x)+0.5, float64(y)+0.5, a, b)
			if v := cover(width/2 - d); v > 0 {
				p := color.NRGBA{uint8(cr >> 8), uint8(cg >> 8), uint8(cb >> 8), uint8(v * 255)}
				img.SetNRGBA(x, y, blend(img.NRGBAAt(x, y), p))
			}
		}
	}
}

func distSeg(px, py float64, a, b [2]float64) float64 {
	vx, vy := b[0]-a[0], b[1]-a[1]
	t := ((px-a[0])*vx + (py-a[1])*vy) / (vx*vx + vy*vy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(a[0]+t*vx), py-(a[1]+t*vy))
}

// cover turns a signed distance into pixel coverage.
func cover(d float64) float64 { return math.Max(0, math.Min(1, d+0.5)) }

// blend puts src over dst.
func blend(dst, src color.NRGBA) color.NRGBA {
	sa, da := float64(src.A)/255, float64(dst.A)/255
	oa := sa + da*(1-sa)
	if oa == 0 {
		return color.NRGBA{}
	}
	mix := func(s, d uint8) uint8 {
		return uint8((float64(s)*sa + float64(d)*da*(1-sa)) / oa)
	}
	return color.NRGBA{mix(src.R, dst.R), mix(src.G, dst.G), mix(src.B, dst.B), uint8(oa * 255)}
}

func encode(img image.Image) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}
