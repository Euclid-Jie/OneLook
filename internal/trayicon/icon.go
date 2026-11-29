// Package trayicon owns the tray icons.
//
// For(state) returns the multi-size ICO that tools/icongen rasterised from
// onelook-icon.svg into assets/ (idle, plus a syncing and an error badge), so
// the tray shows the same mark as the exe and the window. The files are embedded
// on purpose: the exe can be copied out of build/bin and must not read build/
// at runtime.
//
// A small 32x32 RGBA icon is still synthesised by ICO(palette): it is the
// fallback used when an asset is missing or malformed, so the tray never gets an
// invalid image handle.
package trayicon

import (
	"bytes"
	"embed"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"

	xdraw "golang.org/x/image/draw"
)

// size is the edge length of the generated icon in pixels.
const size = 32

// Icon sizes a Windows .ico may carry.
const (
	minICOSize = 1
	maxICOSize = 256
	// pngThreshold is the smallest edge stored as a PNG payload; smaller
	// entries stay 32-bit DIBs so legacy loaders (and the tray) still work.
	pngThreshold = 64
)

// Palette mirrors the tray states (PLAN 8.4).
type Palette struct {
	Background color.NRGBA
	Foreground color.NRGBA
}

// Palettes for the three tray states.
var (
	IdlePalette    = Palette{Background: color.NRGBA{R: 0x2F, G: 0x6F, B: 0xED, A: 0xFF}, Foreground: color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}}
	SyncingPalette = Palette{Background: color.NRGBA{R: 0xE8, G: 0xA3, B: 0x1C, A: 0xFF}, Foreground: color.NRGBA{R: 0x1B, G: 0x1B, B: 0x1B, A: 0xFF}}
	ErrorPalette   = Palette{Background: color.NRGBA{R: 0xD6, G: 0x36, B: 0x3B, A: 0xFF}, Foreground: color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}}
)

// ---------------------------------------------------------------- tray states

// State selects one of the three tray icons (PLAN 8.4). The runtime icon is a
// multi-size ICO rasterised from onelook-icon.svg by tools/icongen; the
// procedural palette icon below stays as the fallback.
type State int

// Tray states.
const (
	// StateIdle is the plain logo.
	StateIdle State = iota
	// StateSyncing adds an amber corner badge to the logo.
	StateSyncing
	// StateError adds a red corner badge to the logo.
	StateError
)

// FileName is the asset file name of the state inside internal/trayicon/assets.
// tools/icongen writes exactly these files.
func (s State) FileName() string {
	switch s {
	case StateSyncing:
		return "tray_syncing.ico"
	case StateError:
		return "tray_error.ico"
	default:
		return "tray_idle.ico"
	}
}

// Palette is the procedural fallback palette of the state.
func (s State) Palette() Palette {
	switch s {
	case StateSyncing:
		return SyncingPalette
	case StateError:
		return ErrorPalette
	default:
		return IdlePalette
	}
}

// BadgeColour is the corner badge colour of the state; ok is false for states
// that have no badge (idle).
func (s State) BadgeColour() (color.NRGBA, bool) {
	switch s {
	case StateSyncing:
		return SyncingPalette.Background, true
	case StateError:
		return ErrorPalette.Background, true
	default:
		return color.NRGBA{}, false
	}
}

// ICO returns a single-image 32x32 ICO for the palette (the runtime fallback
// when no asset file is embedded).
func ICO(p Palette) []byte {
	out, err := buildICO([]*image.NRGBA{render(p)})
	if err != nil {
		return nil
	}
	return out
}

// EncodeICO builds a multi-resolution Windows icon from one source image.
//
// It is what the build-time asset generator (tools/icongen) uses: the SVG is
// rasterised once at a high resolution and every requested size is derived from
// it, so the exe, the task bar and the window share one graphic.
func EncodeICO(src image.Image, sizes []int) ([]byte, error) {
	if src == nil {
		return nil, fmt.Errorf("trayicon: nil source image")
	}
	if len(sizes) == 0 {
		return nil, fmt.Errorf("trayicon: no icon sizes requested")
	}
	images := make([]*image.NRGBA, 0, len(sizes))
	for _, edge := range sizes {
		if edge < minICOSize || edge > maxICOSize {
			return nil, fmt.Errorf("trayicon: icon size %d outside %d..%d", edge, minICOSize, maxICOSize)
		}
		images = append(images, Scale(src, edge))
	}
	return buildICO(images)
}

// Scale resamples src to an edge x edge NRGBA image.
func Scale(src image.Image, edge int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, edge, edge))
	// CatmullRom keeps the rounded corners clean when the 20x20 viewBox is
	// blown up to 256px and shrunk again to 16px.
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

// buildICO assembles the ICO container (header + directory + payloads).
func buildICO(images []*image.NRGBA) ([]byte, error) {
	if len(images) == 0 {
		return nil, fmt.Errorf("trayicon: no images to encode")
	}
	payloads := make([][]byte, len(images))
	for i, img := range images {
		if img.Bounds().Dx() >= pngThreshold {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				return nil, fmt.Errorf("trayicon: encode %dpx PNG: %w", img.Bounds().Dx(), err)
			}
			payloads[i] = buf.Bytes()
			continue
		}
		payloads[i] = dibFor(img)
	}

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))           // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))           // type: icon
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(images))) // image count
	offset := uint32(6 + 16*len(images))
	for i, img := range images {
		bounds := img.Bounds()
		buf.WriteByte(dimByte(bounds.Dx()))                                   // width (0 means 256)
		buf.WriteByte(dimByte(bounds.Dy()))                                   // height (0 means 256)
		buf.WriteByte(0)                                                      // palette colours
		buf.WriteByte(0)                                                      // reserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))                // planes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))               // bit count
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(payloads[i]))) // bytes in resource
		_ = binary.Write(&buf, binary.LittleEndian, offset)                   // payload offset
		offset += uint32(len(payloads[i]))
	}
	for _, payload := range payloads {
		buf.Write(payload)
	}
	return buf.Bytes(), nil
}

// dimByte encodes an icon directory dimension (256 is stored as 0).
func dimByte(edge int) byte {
	if edge >= 256 {
		return 0
	}
	return byte(edge)
}

// Badge geometry, as fractions of the icon edge. The dot sits in the bottom
// right corner where the logo has no artwork; the gap knocks a transparent ring
// out of the logo so the dot still reads as a separate mark at 16px.
const (
	badgeRadius = 0.24
	badgeCentre = 0.735
	badgeGap    = 0.030
)

// WithBadge returns a copy of src with a status dot in the bottom-right corner,
// which is how the syncing and error tray icons differ from the idle one.
//
// It is what the asset generator (tools/icongen) uses, so the badge geometry
// lives next to the sizes and stays identical across every ICO entry.
func WithBadge(src image.Image, colour color.NRGBA) *image.NRGBA {
	bounds := src.Bounds()
	edge := bounds.Dx()
	out := image.NewNRGBA(image.Rect(0, 0, edge, edge))
	if edge <= 0 {
		return out
	}
	for y := 0; y < edge; y++ {
		for x := 0; x < edge; x++ {
			out.SetNRGBA(x, y, color.NRGBAModel.Convert(src.At(bounds.Min.X+x, bounds.Min.Y+y)).(color.NRGBA))
		}
	}

	f := float64(edge)
	radius := badgeRadius * f
	gap := badgeGap * f
	cx, cy := badgeCentre*f, badgeCentre*f
	for y := 0; y < edge; y++ {
		for x := 0; x < edge; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			switch {
			case d <= radius:
				out.SetNRGBA(x, y, colour)
			case d <= radius+gap:
				// Knock the logo out around the dot (SetNRGBA keeps it exact).
				out.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
	return out
}

// icoSizes validates an ICO container and returns its entry sizes in pixels.
// It is the guard between an embedded asset and systray: a truncated or
// foreign file must never reach SetIcon.
func icoSizes(data []byte) ([]int, error) {
	if len(data) < 6 {
		return nil, fmt.Errorf("trayicon: %d bytes is too short for an ICO", len(data))
	}
	if reserved := binary.LittleEndian.Uint16(data[0:2]); reserved != 0 {
		return nil, fmt.Errorf("trayicon: ICO reserved field = %d", reserved)
	}
	if kind := binary.LittleEndian.Uint16(data[2:4]); kind != 1 {
		return nil, fmt.Errorf("trayicon: ICO type = %d; want 1", kind)
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count == 0 {
		return nil, fmt.Errorf("trayicon: ICO carries no images")
	}
	dirEnd := 6 + 16*count
	if dirEnd > len(data) {
		return nil, fmt.Errorf("trayicon: ICO directory (%d entries) exceeds %d bytes", count, len(data))
	}
	sizes := make([]int, 0, count)
	for i := 0; i < count; i++ {
		entry := data[6+16*i : 6+16*(i+1)]
		edge := int(entry[0])
		if edge == 0 {
			edge = 256
		}
		length := binary.LittleEndian.Uint32(entry[8:12])
		offset := binary.LittleEndian.Uint32(entry[12:16])
		if length == 0 || int(offset)+int(length) > len(data) {
			return nil, fmt.Errorf("trayicon: ICO entry %d (%d bytes at %d) exceeds the file (%d bytes)",
				i, length, offset, len(data))
		}
		sizes = append(sizes, edge)
	}
	return sizes, nil
}

// usable returns data when it is a plausible ICO, otherwise the procedural
// fallback icon of the palette. It never returns an empty slice.
func usable(data []byte, fallback Palette) []byte {
	if _, err := icoSizes(data); err != nil {
		return ICO(fallback)
	}
	return data
}

// assets holds the tray icons rasterised from onelook-icon.svg by
// tools/icongen. The files are embedded on purpose: the exe can be copied out
// of build/bin, so it must not read build/ at runtime.
//
//go:embed assets/*.ico
var assets embed.FS

// For returns the tray icon of the state: the embedded multi-size ICO, or the
// procedural 32x32 icon when the asset is missing or malformed. It never
// returns an empty slice, so systray never receives an invalid image handle.
func For(state State) []byte {
	raw, err := assets.ReadFile("assets/" + state.FileName())
	if err != nil {
		return ICO(state.Palette())
	}
	return usable(raw, state.Palette())
}

// PNG returns the icon as PNG bytes (useful for the Wails window icon).
func PNG(p Palette) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, render(p))
	return buf.Bytes()
}

// render draws a rounded square with a ring, anti-aliasing free (crisp at 32px).
func render(p Palette) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	cx, cy := float64(size-1)/2, float64(size-1)/2
	const (
		outer  = 14.0
		inner  = 8.5
		corner = 6.0
	)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x), float64(y)
			dx, dy := fx-cx, fy-cy
			dist := dx*dx + dy*dy

			// Rounded-square background: inside the box but outside the corners.
			inBox := fx >= 1 && fx <= size-2 && fy >= 1 && fy <= size-2
			cornerOK := true
			if (fx < corner && fy < corner) || (fx > size-1-corner && fy < corner) ||
				(fx < corner && fy > size-1-corner) || (fx > size-1-corner && fy > size-1-corner) {
				nx, ny := corner, corner
				if fx > size-1-corner {
					nx = size - 1 - corner
				}
				if fy > size-1-corner {
					ny = size - 1 - corner
				}
				cdx, cdy := fx-nx, fy-ny
				cornerOK = cdx*cdx+cdy*cdy <= corner*corner
			}
			switch {
			case !inBox || !cornerOK:
				img.SetNRGBA(x, y, color.NRGBA{})
			case dist <= outer*outer && dist >= inner*inner:
				img.SetNRGBA(x, y, p.Foreground)
			default:
				img.SetNRGBA(x, y, p.Background)
			}
		}
	}
	return img
}

// dibFor renders the image as a 32-bit bottom-up DIB with an AND mask, which is
// what the Windows icon loader expects.
func dibFor(img *image.NRGBA) []byte {
	const headerSize = 40
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	maskRow := ((w + 31) / 32) * 4
	maskSize := maskRow * h
	pixelSize := w * h * 4

	buf := make([]byte, 0, headerSize+pixelSize+maskSize)
	put := func(v uint32) { buf = binary.LittleEndian.AppendUint32(buf, v) }
	put(headerSize)                                // biSize
	put(uint32(w))                                 // biWidth
	put(uint32(h * 2))                             // biHeight (XOR + AND)
	buf = binary.LittleEndian.AppendUint16(buf, 1) // biPlanes
	buf = binary.LittleEndian.AppendUint16(buf, 32)
	put(0)                 // biCompression = BI_RGB
	put(uint32(pixelSize)) // biSizeImage
	put(0)                 // biXPelsPerMeter
	put(0)                 // biYPelsPerMeter
	put(0)                 // biClrUsed
	put(0)                 // biClrImportant

	// XOR bitmap: bottom-up BGRA.
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(bounds.Min.X+x, bounds.Min.Y+y)
			buf = append(buf, c.B, c.G, c.R, c.A)
		}
	}
	// AND mask: fully transparent when alpha == 0 (kept for legacy loaders).
	for y := h - 1; y >= 0; y-- {
		row := make([]byte, maskRow)
		for x := 0; x < w; x++ {
			if img.NRGBAAt(bounds.Min.X+x, bounds.Min.Y+y).A == 0 {
				row[x/8] |= 1 << uint(7-x%8)
			}
		}
		buf = append(buf, row...)
	}
	return buf
}

// String is a debugging helper.
func (p Palette) String() string {
	return fmt.Sprintf("#%02X%02X%02X", p.Background.R, p.Background.G, p.Background.B)
}
