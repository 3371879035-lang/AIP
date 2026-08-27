// Command generate-aip-icon produces the deterministic, static icon assets used
// by AIP's Windows executable, tray, portable package, and other desktop shells.
// It is a release-asset tool only; the desktop runtime does not import it.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/vector"
)

const canvasSize = 1024

var (
	background = color.RGBA{R: 0x0f, G: 0x15, B: 0x1a, A: 0xff}
	white      = color.RGBA{R: 0xf5, G: 0xf7, B: 0xf8, A: 0xff}
	accent     = color.RGBA{R: 0x18, G: 0xd1, B: 0xc5, A: 0xff}
)

func main() {
	root, err := os.Getwd()
	if err != nil {
		fatal(err)
	}
	mainIcon := render(canvasSize, 0)
	if err := writePNG(filepath.Join(root, "build", "appicon.png"), mainIcon); err != nil {
		fatal(err)
	}
	if err := writeICO(filepath.Join(root, "build", "windows", "icon.ico"), mainIcon); err != nil {
		fatal(err)
	}
	if err := writeICNS(filepath.Join(root, "build", "darwin", "icon.icns"), render(canvasSize, 100)); err != nil {
		fatal(err)
	}
	for _, size := range []int{16, 24, 32, 48, 64, 128, 256, 512} {
		path := filepath.Join(root, "build", "linux", "icons", "hicolor", fmt.Sprintf("%dx%d", size, size), "apps", "reasonix-desktop.png")
		if err := writePNG(path, resize(mainIcon, size)); err != nil {
			fatal(err)
		}
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "generate-aip-icon:", err)
	os.Exit(1)
}

func render(size, inset int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	scale := float64(size) / canvasSize
	if inset > 0 {
		inset = int(float64(inset) * scale)
	}
	max := size - inset
	drawRoundedRect(img, inset, inset, max, max, int(205*scale), background)

	point := func(x, y float64) image.Point { return image.Pt(int(x*scale), int(y*scale)) }
	fillPolygon(img, white, []image.Point{
		point(220, 748), point(445, 246), point(505, 246), point(335, 748),
	})
	fillPolygon(img, white, []image.Point{
		point(519, 246), point(579, 246), point(804, 748), point(689, 748),
	})
	drawThickLine(img, point(348, 616), point(676, 616), int(35*scale), white)
	drawThickLine(img, point(305, 751), point(512, 690), int(22*scale), accent)
	drawThickLine(img, point(512, 690), point(719, 751), int(22*scale), accent)
	drawCircle(img, point(512, 690), int(42*scale), accent)
	return img
}

func drawRoundedRect(img *image.RGBA, minX, minY, maxX, maxY, radius int, fill color.RGBA) {
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			dx, dy := 0, 0
			switch {
			case x < minX+radius:
				dx = minX + radius - x
			case x >= maxX-radius:
				dx = x - (maxX - radius - 1)
			}
			switch {
			case y < minY+radius:
				dy = minY + radius - y
			case y >= maxY-radius:
				dy = y - (maxY - radius - 1)
			}
			if dx > 0 && dy > 0 && dx*dx+dy*dy > radius*radius {
				continue
			}
			img.SetRGBA(x, y, fill)
		}
	}
}

func fillPolygon(dst *image.RGBA, fill color.RGBA, points []image.Point) {
	var r vector.Rasterizer
	r.Reset(dst.Bounds().Dx(), dst.Bounds().Dy())
	r.MoveTo(float32(points[0].X), float32(points[0].Y))
	for _, point := range points[1:] {
		r.LineTo(float32(point.X), float32(point.Y))
	}
	r.ClosePath()
	r.Draw(dst, dst.Bounds(), image.NewUniform(fill), image.Point{})
}

func drawThickLine(dst *image.RGBA, from, to image.Point, width int, fill color.RGBA) {
	if width < 1 {
		width = 1
	}
	dx, dy := to.X-from.X, to.Y-from.Y
	length := intSqrt(dx*dx + dy*dy)
	if length == 0 {
		drawCircle(dst, from, width/2, fill)
		return
	}
	half := width / 2
	nx, ny := -dy*half/length, dx*half/length
	fillPolygon(dst, fill, []image.Point{
		{X: from.X + nx, Y: from.Y + ny}, {X: to.X + nx, Y: to.Y + ny},
		{X: to.X - nx, Y: to.Y - ny}, {X: from.X - nx, Y: from.Y - ny},
	})
	drawCircle(dst, from, half, fill)
	drawCircle(dst, to, half, fill)
}

func drawCircle(dst *image.RGBA, center image.Point, radius int, fill color.RGBA) {
	for y := center.Y - radius; y <= center.Y+radius; y++ {
		for x := center.X - radius; x <= center.X+radius; x++ {
			if x < 0 || y < 0 || x >= dst.Bounds().Dx() || y >= dst.Bounds().Dy() || (x-center.X)*(x-center.X)+(y-center.Y)*(y-center.Y) > radius*radius {
				continue
			}
			dst.SetRGBA(x, y, fill)
		}
	}
}

func intSqrt(value int) int {
	if value <= 0 {
		return 0
	}
	x := value
	for next := (x + value/x) / 2; next < x; next = (x + value/x) / 2 {
		x = next
	}
	return x
}

func resize(source image.Image, size int) image.Image {
	target := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(target, target.Bounds(), source, source.Bounds(), xdraw.Over, nil)
	return target
}

func encodePNG(img image.Image) ([]byte, error) {
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func writePNG(path string, img image.Image) error {
	data, err := encodePNG(img)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func writeICO(path string, source image.Image) error {
	sizes := []int{16, 24, 32, 48, 64, 256}
	frames := make([][]byte, len(sizes))
	for index, size := range sizes {
		frame, err := encodePNG(resize(source, size))
		if err != nil {
			return err
		}
		frames[index] = frame
	}
	var data bytes.Buffer
	if err := binary.Write(&data, binary.LittleEndian, uint16(0)); err != nil {
		return err
	}
	if err := binary.Write(&data, binary.LittleEndian, uint16(1)); err != nil {
		return err
	}
	if err := binary.Write(&data, binary.LittleEndian, uint16(len(frames))); err != nil {
		return err
	}
	offset := 6 + len(frames)*16
	for index, frame := range frames {
		size := sizes[index]
		width := byte(size)
		if size == 256 {
			width = 0
		}
		data.WriteByte(width)
		data.WriteByte(width)
		data.WriteByte(0)
		data.WriteByte(0)
		if err := binary.Write(&data, binary.LittleEndian, uint16(1)); err != nil {
			return err
		}
		if err := binary.Write(&data, binary.LittleEndian, uint16(32)); err != nil {
			return err
		}
		if err := binary.Write(&data, binary.LittleEndian, uint32(len(frame))); err != nil {
			return err
		}
		if err := binary.Write(&data, binary.LittleEndian, uint32(offset)); err != nil {
			return err
		}
		offset += len(frame)
	}
	for _, frame := range frames {
		data.Write(frame)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data.Bytes(), 0o644)
}

func writeICNS(path string, img image.Image) error {
	frame, err := encodePNG(img)
	if err != nil {
		return err
	}
	var data bytes.Buffer
	data.WriteString("icns")
	if err := binary.Write(&data, binary.BigEndian, uint32(8+8+len(frame))); err != nil {
		return err
	}
	data.WriteString("ic10")
	if err := binary.Write(&data, binary.BigEndian, uint32(8+len(frame))); err != nil {
		return err
	}
	data.Write(frame)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data.Bytes(), 0o644)
}
