package trayicon

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"slices"
	"testing"
)

// traySizes is the entry list tools/icongen writes into each state ICO; Windows
// picks one of them per DPI for the notification area.
var traySizes = []int{16, 20, 24, 32, 48}

var trayStates = []State{StateIdle, StateSyncing, StateError}

// TestEmbeddedTrayIcons covers AC-B1: the three embedded ICOs decode, carry the
// DPI size set, are distinct and really draw the logo (not an empty image).
func TestEmbeddedTrayIcons(t *testing.T) {
	seen := make(map[string]State, len(trayStates))
	for _, state := range trayStates {
		data := For(state)
		if len(data) == 0 {
			t.Fatalf("%s: For returned no bytes", state.FileName())
		}
		if _, err := assets.ReadFile("assets/" + state.FileName()); err != nil {
			t.Fatalf("%s is not embedded: %v", state.FileName(), err)
		}
		sizes, err := icoSizes(data)
		if err != nil {
			t.Fatalf("%s: %v", state.FileName(), err)
		}
		for _, want := range traySizes {
			if !slices.Contains(sizes, want) {
				t.Fatalf("%s sizes = %v; want every of %v", state.FileName(), sizes, traySizes)
			}
		}
		if other, ok := seen[string(data)]; ok {
			t.Fatalf("%s is byte-identical to %s; the states must differ",
				state.FileName(), other.FileName())
		}
		seen[string(data)] = state
	}

	// The idle icon is the SVG logo, not the procedural 32x32 fallback.
	if fallback := ICO(IdlePalette); bytes.Equal(For(StateIdle), fallback) {
		t.Fatal("the idle tray icon is still the procedural fallback, not the embedded logo")
	}

	// ...and it is not a blank image: the check mark covers a large share of
	// the canvas, the corners stay transparent.
	idle := decodeEntry(t, For(StateIdle), 32)
	opaque := 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			if _, _, _, a := idle.At(x, y).RGBA(); a > 0 {
				opaque++
			}
		}
	}
	if opaque < 32*32/5 {
		t.Fatalf("idle 32px entry has only %d opaque pixels; the logo is missing", opaque)
	}
	if _, _, _, a := idle.At(0, 0).RGBA(); a != 0 {
		t.Fatal("idle icon corner must stay transparent")
	}
}

// TestTrayBadgesDifferFromIdle pins the badge: syncing and error paint their
// palette colour into the bottom-right corner where the idle logo has nothing.
func TestTrayBadgesDifferFromIdle(t *testing.T) {
	const edge = 32
	f := float64(edge)
	cx, cy := int(badgeCentre*f), int(badgeCentre*f)

	idlePixel := color.NRGBAModel.Convert(decodeEntry(t, For(StateIdle), edge).At(cx, cy)).(color.NRGBA)
	for _, state := range []State{StateSyncing, StateError} {
		want, ok := state.BadgeColour()
		if !ok {
			t.Fatalf("%s has no badge colour", state.FileName())
		}
		img := decodeEntry(t, For(state), edge)
		got := color.NRGBAModel.Convert(img.At(cx, cy)).(color.NRGBA)
		if got.A != 0xFF || !near(got, want, 12) {
			t.Fatalf("%s badge pixel = %+v; want ≈%+v", state.FileName(), got, want)
		}
		if near(idlePixel, want, 12) {
			t.Fatalf("%s badge colour is already in the idle icon; the states would be indistinguishable",
				state.FileName())
		}
	}
}

// TestUsableFallsBackOnBadAsset covers the other half of AC-B1: an empty or
// damaged asset must degrade to the procedural icon, never to zero bytes (which
// would hand systray an invalid image handle).
func TestUsableFallsBackOnBadAsset(t *testing.T) {
	good := For(StateError)
	fallback := ICO(IdlePalette)

	cases := map[string][]byte{
		"nil":          nil,
		"empty":        {},
		"garbage":      []byte("this is not an icon at all"),
		"header only":  good[:6],
		"truncated":    good[:len(good)-8],
		"png payload?": PNG(IdlePalette),
	}
	for name, data := range cases {
		got := usable(data, IdlePalette)
		if len(got) == 0 {
			t.Fatalf("%s: usable returned no bytes", name)
		}
		if !bytes.Equal(got, fallback) {
			t.Fatalf("%s: usable did not fall back to the procedural icon", name)
		}
	}

	// A well-formed ICO is passed through untouched.
	if got := usable(good, IdlePalette); !bytes.Equal(got, good) {
		t.Fatal("usable must pass a valid ICO through")
	}
}

func TestStateNames(t *testing.T) {
	for state, want := range map[State]string{
		StateIdle:    "tray_idle.ico",
		StateSyncing: "tray_syncing.ico",
		StateError:   "tray_error.ico",
	} {
		if got := state.FileName(); got != want {
			t.Fatalf("FileName(%d) = %q; want %q", state, got, want)
		}
	}
	if _, ok := StateIdle.BadgeColour(); ok {
		t.Fatal("the idle state must not carry a badge")
	}
}

// near reports whether two colours differ by at most tol per channel.
func near(a, b color.NRGBA, tol int) bool {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) <= tol &&
		abs(int(a.G)-int(b.G)) <= tol &&
		abs(int(a.B)-int(b.B)) <= tol
}

// decodeEntry extracts the edge x edge image of an ICO (PNG or 32-bit DIB).
func decodeEntry(t *testing.T, ico []byte, edge int) image.Image {
	t.Helper()
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	for i := 0; i < count; i++ {
		entry := ico[6+16*i : 6+16*(i+1)]
		got := int(entry[0])
		if got == 0 {
			got = 256
		}
		if got != edge {
			continue
		}
		length := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		payload := ico[offset : offset+length]
		if bytes.HasPrefix(payload, []byte("\x89PNG\r\n\x1a\n")) {
			img, err := png.Decode(bytes.NewReader(payload))
			if err != nil {
				t.Fatalf("%dpx entry is not a decodable PNG: %v", edge, err)
			}
			return img
		}
		return decodeDIB(t, payload)
	}
	t.Fatalf("ICO carries no %dpx entry", edge)
	return nil
}

// decodeDIB turns the 32-bit bottom-up BGRA payload into an image.
func decodeDIB(t *testing.T, payload []byte) *image.NRGBA {
	t.Helper()
	if len(payload) < 40 {
		t.Fatalf("DIB header is %d bytes; want 40", len(payload))
	}
	w := int(binary.LittleEndian.Uint32(payload[4:8]))
	h := int(binary.LittleEndian.Uint32(payload[8:12])) / 2 // XOR + AND
	pixels := payload[40:]
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 {
		t.Fatalf("DIB is %dx%d with %d pixel bytes", w, h, len(pixels))
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := pixels[(h-1-y)*w*4:]
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: row[x*4+2],
				G: row[x*4+1],
				B: row[x*4+0],
				A: row[x*4+3],
			})
		}
	}
	return img
}
