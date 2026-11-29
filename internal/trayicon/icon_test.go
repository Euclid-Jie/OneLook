package trayicon

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestICOHeaderAndPayload(t *testing.T) {
	ico := ICO(IdlePalette)
	if len(ico) < 6+16+40 {
		t.Fatalf("ICO is %d bytes; too small", len(ico))
	}
	reserved := binary.LittleEndian.Uint16(ico[0:2])
	kind := binary.LittleEndian.Uint16(ico[2:4])
	count := binary.LittleEndian.Uint16(ico[4:6])
	if reserved != 0 || kind != 1 || count != 1 {
		t.Fatalf("ICO header = %d/%d/%d; want 0/1/1", reserved, kind, count)
	}
	if ico[6] != size || ico[7] != size {
		t.Fatalf("icon size = %dx%d; want %dx%d", ico[6], ico[7], size, size)
	}
	if bitCount := binary.LittleEndian.Uint16(ico[12:14]); bitCount != 32 {
		t.Fatalf("bit count = %d; want 32", bitCount)
	}
	payloadLen := binary.LittleEndian.Uint32(ico[14:18])
	offset := binary.LittleEndian.Uint32(ico[18:22])
	if offset != 6+16 {
		t.Fatalf("payload offset = %d; want 22", offset)
	}
	if int(offset)+int(payloadLen) > len(ico) {
		t.Fatalf("payload (%d bytes at %d) exceeds the ICO (%d bytes)", payloadLen, offset, len(ico))
	}

	// The DIB header declares double height (XOR + AND mask).
	dib := ico[offset:]
	if biSize := binary.LittleEndian.Uint32(dib[0:4]); biSize != 40 {
		t.Fatalf("BITMAPINFOHEADER size = %d; want 40", biSize)
	}
	if h := binary.LittleEndian.Uint32(dib[8:12]); h != uint32(size*2) {
		t.Fatalf("biHeight = %d; want %d", h, size*2)
	}
	wantLen := 40 + size*size*4 + ((size+31)/32)*4*size
	if int(payloadLen) != wantLen {
		t.Fatalf("payload = %d bytes; want %d", payloadLen, wantLen)
	}
}

func TestPNGIsDecodable(t *testing.T) {
	raw := PNG(ErrorPalette)
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("PNG decode: %v", err)
	}
	if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
		t.Fatalf("PNG size = %v; want %dx%d", img.Bounds().Size(), size, size)
	}
	// Corners are transparent, the ring's top-middle pixel is opaque.
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("corner alpha = %d; corners must be transparent", a)
	}
	if _, _, _, a := img.At(size/2, 1).RGBA(); a == 0 {
		t.Fatal("top-centre pixel must be part of the icon body")
	}
}

func TestEncodeICOMultiSize(t *testing.T) {
	sizes := []int{16, 32, 48, 64, 128, 256}
	src := render(IdlePalette)
	data, err := EncodeICO(src, sizes)
	if err != nil {
		t.Fatalf("EncodeICO: %v", err)
	}
	if count := binary.LittleEndian.Uint16(data[4:6]); int(count) != len(sizes) {
		t.Fatalf("image count = %d; want %d", count, len(sizes))
	}
	for i, want := range sizes {
		entry := data[6+i*16 : 6+(i+1)*16]
		edge := int(entry[0])
		if edge == 0 {
			edge = 256
		}
		if edge != want {
			t.Fatalf("entry %d edge = %d; want %d", i, edge, want)
		}
		if bitCount := binary.LittleEndian.Uint16(entry[6:8]); bitCount != 32 {
			t.Fatalf("entry %d bit count = %d; want 32", i, bitCount)
		}
		length := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		if offset+length > len(data) || length == 0 {
			t.Fatalf("entry %d payload (%d bytes at %d) exceeds the ICO (%d bytes)",
				i, length, offset, len(data))
		}
		if want >= pngThreshold {
			if _, err := png.Decode(bytes.NewReader(data[offset : offset+length])); err != nil {
				t.Fatalf("entry %d is not a decodable PNG: %v", i, err)
			}
			continue
		}
		// Small entries stay 32-bit DIBs with a double height (XOR + AND).
		dib := data[offset : offset+length]
		if h := binary.LittleEndian.Uint32(dib[8:12]); h != uint32(want*2) {
			t.Fatalf("entry %d biHeight = %d; want %d", i, h, want*2)
		}
	}
}

func TestEncodeICORejectsBadInput(t *testing.T) {
	if _, err := EncodeICO(nil, []int{32}); err == nil {
		t.Fatal("a nil source image must be rejected")
	}
	if _, err := EncodeICO(render(IdlePalette), nil); err == nil {
		t.Fatal("an empty size list must be rejected")
	}
	if _, err := EncodeICO(render(IdlePalette), []int{0}); err == nil {
		t.Fatal("size 0 must be rejected")
	}
	if _, err := EncodeICO(render(IdlePalette), []int{512}); err == nil {
		t.Fatal("size 512 must be rejected (ICO caps at 256)")
	}
}

func TestScaleProducesRequestedEdge(t *testing.T) {
	img := Scale(render(IdlePalette), 16)
	if got := img.Bounds().Dx(); got != 16 {
		t.Fatalf("scaled edge = %d; want 16", got)
	}
	// The centre of the icon body stays opaque, the corner stays transparent.
	if _, _, _, a := img.At(8, 8).RGBA(); a == 0 {
		t.Fatal("scaled centre must stay opaque")
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatal("scaled corner must stay transparent")
	}
}

func TestPalettesDiffer(t *testing.T) {
	if IdlePalette.Background == ErrorPalette.Background {
		t.Fatal("idle and error palettes must differ")
	}
	if IdlePalette.String() == SyncingPalette.String() {
		t.Fatal("palettes should render distinct colours")
	}
}
