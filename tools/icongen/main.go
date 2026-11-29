// Command icongen rasterises onelook-icon.svg into the Windows assets OneLook
// needs: build/appicon.png (the Wails window/exe icon), a multi-resolution
// build/windows/icon.ico (16/32/48/64/128/256) and the three tray icons in
// internal/trayicon/assets (16/20/24/32/48, idle + syncing + error badge).
//
// It is a build-time tool, not part of the app: run it after changing the SVG.
//
//	go run ./tools/icongen -svg onelook-icon.svg
//
// Everything is pure Go (oksvg + rasterx + x/image/draw), so no ImageMagick,
// PowerShell or other native tooling is required.
//
// oksvg only understands flat fills, so linearGradient fills are resolved here:
// the gradient path is rasterised once into a mask, the ramp is computed from
// the <linearGradient> stops and the two are composited. Without that the icon
// would silently lose its second (blue) shape.
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"

	"onelook/internal/trayicon"
)

func main() {
	var (
		svgPath  = flag.String("svg", "onelook-icon.svg", "source SVG")
		pngPath  = flag.String("png", filepath.Join("build", "appicon.png"), "output PNG (Wails app icon)")
		icoPath  = flag.String("ico", filepath.Join("build", "windows", "icon.ico"), "output multi-size ICO")
		pngEdge  = flag.Int("png-size", 512, "PNG edge length in pixels")
		master   = flag.Int("ico-source", 1024, "master raster size the ICO sizes are resampled from")
		sizesCSV = flag.String("sizes", "16,32,48,64,128,256", "comma separated ICO sizes")
		trayDir  = flag.String("tray-dir", filepath.Join("internal", "trayicon", "assets"),
			"output directory for the idle/syncing/error tray ICOs (empty disables)")
		traySizes = flag.String("tray-sizes", "16,20,24,32,48",
			"comma separated tray ICO sizes (Windows picks one per DPI)")
		inspect = flag.String("inspect", "", "parse an existing .ico/.png and print its entries")
	)
	flag.Parse()

	if *inspect != "" {
		if err := inspectFile(*inspect); err != nil {
			fmt.Fprintf(os.Stderr, "icongen: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := run(*svgPath, *pngPath, *icoPath, *pngEdge, *master, *sizesCSV, *trayDir, *traySizes); err != nil {
		fmt.Fprintf(os.Stderr, "icongen: %v\n", err)
		os.Exit(1)
	}
}

func run(svgPath, pngPath, icoPath string, pngEdge, masterEdge int, sizesCSV, trayDir, traySizesCSV string) error {
	sizes, err := parseSizes(sizesCSV)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(svgPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", svgPath, err)
	}
	art := parseArtwork(string(raw))

	// The window icon is rasterised at its exact target size: SVG scaling is
	// exact, so there is no reason to resample.
	pngImg, err := art.render(pngEdge)
	if err != nil {
		return err
	}
	if err := writeImagePNG(pngPath, pngImg); err != nil {
		return err
	}

	// One high-resolution master keeps the 16px tray-size entry consistent with
	// the 256px entry.
	srcEdge := masterEdge
	for _, edge := range sizes {
		if edge*2 > srcEdge {
			srcEdge = edge * 2
		}
	}
	master, err := art.render(srcEdge)
	if err != nil {
		return err
	}
	ico, err := trayicon.EncodeICO(master, sizes)
	if err != nil {
		return err
	}
	if err := writeFile(icoPath, ico); err != nil {
		return err
	}

	fmt.Printf("icongen: %s -> master %dx%d (%d gradient fills)\n",
		svgPath, srcEdge, srcEdge, len(art.gradients))
	fmt.Printf("icongen: %s %dx%d %d bytes\n", pngPath, pngEdge, pngEdge, fileSize(pngPath))
	fmt.Printf("icongen: %s sizes=%v %d bytes\n", icoPath, sizes, fileSize(icoPath))
	if trayDir != "" {
		if err := writeTrayIcons(art, trayDir, traySizesCSV); err != nil {
			return err
		}
	}
	return nil
}

// writeTrayIcons writes the three tray states as multi-size ICOs: idle is the
// plain logo, syncing and error carry a corner badge (see trayicon.WithBadge).
//
// The ICOs are embedded in the binary, so the runtime never reads build/ (the
// exe may be copied elsewhere on its own).
func writeTrayIcons(art *artwork, dir, sizesCSV string) error {
	sizes, err := parseSizes(sizesCSV)
	if err != nil {
		return fmt.Errorf("tray sizes: %w", err)
	}
	// 3x headroom over the largest entry keeps the badge edge clean after the
	// CatmullRom downscale.
	masterEdge := 256
	for _, edge := range sizes {
		if edge*3 > masterEdge {
			masterEdge = edge * 3
		}
	}
	src, err := art.render(masterEdge)
	if err != nil {
		return err
	}
	for _, state := range []trayicon.State{trayicon.StateIdle, trayicon.StateSyncing, trayicon.StateError} {
		var img image.Image = src
		if colour, ok := state.BadgeColour(); ok {
			img = trayicon.WithBadge(src, colour)
		}
		data, err := trayicon.EncodeICO(img, sizes)
		if err != nil {
			return err
		}
		path := filepath.Join(dir, state.FileName())
		if err := writeFile(path, data); err != nil {
			return err
		}
		fmt.Printf("icongen: %s sizes=%v %d bytes\n", path, sizes, fileSize(path))
	}
	return nil
}

// ---------------------------------------------------------------- SVG artwork

var (
	urlFillRe  = regexp.MustCompile(`url\(#[A-Za-z0-9_.:-]+\)`)
	flatFillRe = regexp.MustCompile(`fill="#[0-9A-Fa-f]{3,8}"`)
	gradientRe = regexp.MustCompile(`(?s)<linearGradient\b[^>]*>.*?</linearGradient>`)
	idAttrRe   = regexp.MustCompile(`\bid="([^"]+)"`)
	attrRe     = regexp.MustCompile(`\b(x1|y1|x2|y2|offset|stop-color)="([^"]+)"`)
	stopRe     = regexp.MustCompile(`(?s)<stop\b[^>]*>`)
	viewBoxRe  = regexp.MustCompile(`viewBox="([-0-9. ]+)"`)
)

// artwork is one parsed SVG: the text plus the gradients oksvg cannot draw.
type artwork struct {
	source    string
	viewBox   [2]float64 // user-space width/height
	gradients []gradient
}

type gradient struct {
	id    string
	x1    float64
	y1    float64
	x2    float64
	y2    float64
	stops []gradientStop
}

type gradientStop struct {
	offset float64
	color  color.NRGBA
}

func parseArtwork(source string) *artwork {
	a := &artwork{source: source, viewBox: [2]float64{20, 20}}
	if m := viewBoxRe.FindStringSubmatch(source); m != nil {
		fields := strings.Fields(m[1])
		if len(fields) == 4 {
			if w, err := strconv.ParseFloat(fields[2], 64); err == nil && w > 0 {
				a.viewBox[0] = w
			}
			if h, err := strconv.ParseFloat(fields[3], 64); err == nil && h > 0 {
				a.viewBox[1] = h
			}
		}
	}
	for _, block := range gradientRe.FindAllString(source, -1) {
		g := gradient{}
		if m := idAttrRe.FindStringSubmatch(block); m != nil {
			g.id = m[1]
		}
		if g.id == "" {
			continue
		}
		for _, m := range attrRe.FindAllStringSubmatch(block, -1) {
			value, err := strconv.ParseFloat(strings.TrimSuffix(m[2], "%"), 64)
			if err != nil {
				continue
			}
			switch m[1] {
			case "x1":
				g.x1 = value
			case "y1":
				g.y1 = value
			case "x2":
				g.x2 = value
			case "y2":
				g.y2 = value
			}
		}
		for _, rawStop := range stopRe.FindAllString(block, -1) {
			stop := gradientStop{}
			for _, m := range attrRe.FindAllStringSubmatch(rawStop, -1) {
				switch m[1] {
				case "offset":
					value := strings.TrimSuffix(m[2], "%")
					if v, err := strconv.ParseFloat(value, 64); err == nil {
						if strings.HasSuffix(m[2], "%") {
							v /= 100
						}
						stop.offset = v
					}
				case "stop-color":
					if c, err := oksvg.ParseSVGColor(m[2]); err == nil {
						r, g, b, al := c.RGBA()
						stop.color = color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(al >> 8)}
					}
				}
			}
			g.stops = append(g.stops, stop)
		}
		if len(g.stops) > 0 {
			a.gradients = append(a.gradients, g)
		}
	}
	return a
}

// render rasterises the artwork at edge x edge, resolving gradient fills.
func (a *artwork) render(edge int) (image.Image, error) {
	if edge <= 0 {
		return nil, fmt.Errorf("render: bad edge %d", edge)
	}
	if len(a.gradients) == 0 {
		return rasterize(a.source, edge)
	}

	// Pass 1: the flat shapes; gradient-filled paths are dropped here.
	base, err := rasterize(urlFillRe.ReplaceAllString(a.source, "none"), edge)
	if err != nil {
		return nil, err
	}
	flat, ok := base.(*image.NRGBA)
	if !ok {
		flat = trayicon.Scale(base, edge)
	}

	// Pass 2 (per gradient): the gradient path as a white mask.
	for _, g := range a.gradients {
		masked := flatFillRe.ReplaceAllString(a.source, `fill="none"`)
		masked = strings.ReplaceAll(masked, "url(#"+g.id+")", "#FFFFFF")
		rendered, err := rasterize(masked, edge)
		if err != nil {
			return nil, err
		}
		mask, ok := rendered.(*image.NRGBA)
		if !ok {
			mask = trayicon.Scale(rendered, edge)
		}
		composite(flat, mask, a.paint(g, edge))
	}
	return flat, nil
}

// paint builds the linear gradient ramp in user space mapped onto the raster.
func (a *artwork) paint(g gradient, edge int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, edge, edge))
	dx, dy := g.x2-g.x1, g.y2-g.y1
	lengthSq := dx*dx + dy*dy
	scaleX := a.viewBox[0] / float64(edge)
	scaleY := a.viewBox[1] / float64(edge)
	for y := 0; y < edge; y++ {
		uy := (float64(y) + 0.5) * scaleY
		for x := 0; x < edge; x++ {
			ux := (float64(x) + 0.5) * scaleX
			t := 0.0
			if lengthSq > 0 {
				t = ((ux-g.x1)*dx + (uy-g.y1)*dy) / lengthSq
			}
			img.SetNRGBA(x, y, lerpStops(g.stops, math.Max(0, math.Min(1, t))))
		}
	}
	return img
}

// lerpStops interpolates the stop colours at t (stops are sorted by offset).
func lerpStops(stops []gradientStop, t float64) color.NRGBA {
	if len(stops) == 1 || t <= stops[0].offset {
		return stops[0].color
	}
	last := stops[len(stops)-1]
	if t >= last.offset {
		return last.color
	}
	for i := 1; i < len(stops); i++ {
		hi, lo := stops[i], stops[i-1]
		if t > hi.offset {
			continue
		}
		span := hi.offset - lo.offset
		if span <= 0 {
			return hi.color
		}
		f := (t - lo.offset) / span
		blend := func(l, h uint8) uint8 { return uint8(float64(l) + (float64(h)-float64(l))*f) }
		return color.NRGBA{
			R: blend(lo.color.R, hi.color.R),
			G: blend(lo.color.G, hi.color.G),
			B: blend(lo.color.B, hi.color.B),
			A: blend(lo.color.A, hi.color.A),
		}
	}
	return last.color
}

// composite draws src through mask's alpha on top of dst (straight alpha).
func composite(dst, mask, src *image.NRGBA) {
	bounds := dst.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			a := float64(mask.NRGBAAt(x, y).A) / 255
			if a <= 0 {
				continue
			}
			s := src.NRGBAAt(x, y)
			sa := a * float64(s.A) / 255
			d := dst.NRGBAAt(x, y)
			da := float64(d.A) / 255
			outA := sa + da*(1-sa)
			if outA <= 0 {
				continue
			}
			blend := func(sc, dc uint8) uint8 {
				v := (float64(sc)*sa + float64(dc)*da*(1-sa)) / outA
				return uint8(math.Round(math.Max(0, math.Min(255, v))))
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: blend(s.R, d.R),
				G: blend(s.G, d.G),
				B: blend(s.B, d.B),
				A: uint8(math.Round(math.Max(0, math.Min(255, outA*255)))),
			})
		}
	}
}

// rasterize draws SVG text into an NRGBA image of edge x edge.
func rasterize(source string, edge int) (image.Image, error) {
	icon, err := oksvg.ReadIconStream(strings.NewReader(source), oksvg.WarnErrorMode)
	if err != nil {
		return nil, fmt.Errorf("parse svg: %w", err)
	}
	icon.SetTarget(0, 0, float64(edge), float64(edge))
	canvas := image.NewRGBA(image.Rect(0, 0, edge, edge))
	scanner := rasterx.NewScannerGV(edge, edge, canvas, canvas.Bounds())
	icon.Draw(rasterx.NewDasher(edge, edge, scanner), 1.0)
	return trayicon.Scale(canvas, edge), nil
}

// ------------------------------------------------------------------- output

func writeImagePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return writeFile(path, buf.Bytes())
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

// inspectFile prints what a generated asset actually contains, so the build can
// be checked without a Windows property dialog.
func inspectFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if strings.HasSuffix(strings.ToLower(path), ".png") {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
		fmt.Printf("%s: PNG %dx%d %d bytes\n", path, img.Bounds().Dx(), img.Bounds().Dy(), len(data))
		return nil
	}
	if len(data) < 6 {
		return fmt.Errorf("%s: too short for an icon", path)
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	fmt.Printf("%s: ICO %d entries %d bytes\n", path, count, len(data))
	for i := 0; i < count && 6+16*(i+1) <= len(data); i++ {
		entry := data[6+i*16 : 6+(i+1)*16]
		edge := int(entry[0])
		if edge == 0 {
			edge = 256
		}
		size := binary.LittleEndian.Uint32(entry[8:12])
		offset := binary.LittleEndian.Uint32(entry[12:16])
		kind := "DIB"
		if int(offset+size) <= len(data) {
			if _, err := png.Decode(bytes.NewReader(data[offset : offset+size])); err == nil {
				kind = "PNG"
			}
		}
		fmt.Printf("  %dx%d %s %d bytes @%d\n", edge, edge, kind, size, offset)
	}
	return nil
}

func parseSizes(csv string) ([]int, error) {
	parts := strings.Split(csv, ",")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		edge, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("bad size %q", part)
		}
		out = append(out, edge)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no sizes requested")
	}
	return out, nil
}
