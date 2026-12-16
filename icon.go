package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// trayIcon draws the Hindsight mark (a teal disc with a dark "H") and wraps the PNG in an .ico,
// which is what the Windows tray wants. Drawn in code so there's no binary asset to keep around.
func trayIcon() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	teal := color.NRGBA{0x4f, 0xd1, 0xc5, 0xff}
	dark := color.NRGBA{0x0b, 0x0d, 0x12, 0xff}
	c := float64(size-1) / 2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			d := math.Hypot(float64(x)-c, float64(y)-c)
			switch {
			case d <= 15:
				img.Set(x, y, teal)
			case d <= 16: // soft edge
				a := uint8(255 * (16 - d))
				img.Set(x, y, color.NRGBA{teal.R, teal.G, teal.B, a})
			}
		}
	}
	// The "H": two posts and a bar.
	fill := func(x0, y0, x1, y1 int) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.Set(x, y, dark)
			}
		}
	}
	fill(9, 8, 13, 24)
	fill(19, 8, 23, 24)
	fill(13, 14, 19, 18)

	var pngData bytes.Buffer
	_ = png.Encode(&pngData, img)

	var ico bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&ico, le, [3]uint16{0, 1, 1}) // reserved, type (icon), image count
	ico.Write([]byte{size, size, 0, 0})            // width, height, palette, reserved
	_ = binary.Write(&ico, le, [2]uint16{1, 32})   // planes, bits per pixel
	_ = binary.Write(&ico, le, uint32(pngData.Len()))
	_ = binary.Write(&ico, le, uint32(6+16)) // image data starts after the header and one entry
	ico.Write(pngData.Bytes())
	return ico.Bytes()
}
