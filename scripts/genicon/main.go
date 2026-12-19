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
)

type iconImage struct {
	size  int
	data  []byte // DIB (for <=64) or PNG (for >=128)
	isPNG bool
}

func main() {
	outDir := flag.String("out", ".", "Repository root directory")
	arch := flag.String("arch", "amd64", "Target Windows GOARCH (amd64, 386, arm64)")
	flag.Parse()

	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	icons := make([]iconImage, 0, len(sizes))

	var previewPNG []byte
	for _, sz := range sizes {
		img := renderIcon(sz)
		if sz == 256 {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				fatalf("encode 256px png: %v", err)
			}
			previewPNG = buf.Bytes()
		}
		if sz >= 128 {
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				fatalf("encode %dpx png: %v", sz, err)
			}
			icons = append(icons, iconImage{size: sz, data: buf.Bytes(), isPNG: true})
		} else {
			icons = append(icons, iconImage{size: sz, data: encodeDIB(img), isPNG: false})
		}
	}

	assetsDir := filepath.Join(*outDir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		fatalf("mkdir assets: %v", err)
	}

	icoBytes := buildICO(icons)
	icoPath := filepath.Join(assetsDir, "gemini-bridge.ico")
	if err := os.WriteFile(icoPath, icoBytes, 0o644); err != nil {
		fatalf("write ico: %v", err)
	}

	pngPath := filepath.Join(assetsDir, "gemini-bridge.png")
	if err := os.WriteFile(pngPath, previewPNG, 0o644); err != nil {
		fatalf("write png: %v", err)
	}

	sysoBytes, err := buildSYSO(icons, *arch)
	if err != nil {
		fatalf("build syso: %v", err)
	}

	targets := []string{
		filepath.Join(*outDir, "cmd", "gemini-bridge", fmt.Sprintf("resource_windows_%s.syso", *arch)),
		filepath.Join(*outDir, "cmd", "gb", fmt.Sprintf("resource_windows_%s.syso", *arch)),
	}
	for _, target := range targets {
		if err := os.WriteFile(target, sysoBytes, 0o644); err != nil {
			fatalf("write %s: %v", target, err)
		}
		fmt.Printf("generated %s (%d bytes)\n", target, len(sysoBytes))
	}
	fmt.Printf("generated %s (%d bytes)\n", icoPath, len(icoBytes))
	fmt.Printf("generated %s (%d bytes)\n", pngPath, len(previewPNG))
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "genicon: "+format+"\n", args...)
	os.Exit(1)
}

// renderIcon renders the gemini-bridge emblem using 4x4 supersampled anti-aliasing.
// Palette matches internal/desktop/tray.go: deep slate badge, sky-blue rim, emerald terminal prompt >_.
func renderIcon(size int) *image.NRGBA {
	const ss = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	inv := 1.0 / float64(size)

	// Normalized coordinates in [0, 1]
	const (
		margin = 0.055
		boxW   = 1.0 - 2*margin
		radius = 0.23
		border = 0.058
	)

	// Prompt glyph geometry (normalized)
	const (
		chevX1 = 0.255
		chevY1 = 0.325
		chevX2 = 0.475
		chevY2 = 0.500
		chevY3 = 0.675
		undX1  = 0.535
		undX2  = 0.745
		undY   = 0.675
	)

	// Slightly thicker stroke at tiny sizes so 16x16 stays crisp.
	strokeR := 0.044
	if size <= 24 {
		strokeR = 0.052
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var rAcc, gAcc, bAcc, aAcc float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					u := (float64(x) + (float64(sx)+0.5)/ss) * inv
					v := (float64(y) + (float64(sy)+0.5)/ss) * inv
					sr, sg, sb, sa := sampleIcon(u, v, margin, boxW, radius, border,
						chevX1, chevY1, chevX2, chevY2, chevY3, undX1, undX2, undY, strokeR)
					rAcc += sr * sa
					gAcc += sg * sa
					bAcc += sb * sa
					aAcc += sa
				}
			}
			const total = float64(ss * ss)
			a := aAcc / total
			if a <= 0.001 {
				continue
			}
			r := clampByte((rAcc / aAcc) * 255.0)
			g := clampByte((gAcc / aAcc) * 255.0)
			b := clampByte((bAcc / aAcc) * 255.0)
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: clampByte(a * 255.0)})
		}
	}
	return img
}

func sampleIcon(
	u, v, margin, boxW, radius, border float64,
	chevX1, chevY1, chevX2, chevY2, chevY3, undX1, undX2, undY, strokeR float64,
) (r, g, b, a float64) {
	d := roundedRectSDF(u, v, margin, margin, boxW, boxW, radius)
	if d > 0 {
		return 0, 0, 0, 0
	}

	// Base vertical gradient inside badge (#152036 -> #0C111C)
	t := clamp01((v - margin) / boxW)
	r = lerp(21.0/255.0, 12.0/255.0, t)
	g = lerp(32.0/255.0, 17.0/255.0, t)
	b = lerp(54.0/255.0, 28.0/255.0, t)
	a = 1.0

	// Subtle cyan radial glow near top-left
	glowDist := math.Hypot(u-0.30, v-0.25)
	glow := math.Exp(-glowDist*glowDist*6.0) * 0.14
	r = clamp01(r + glow*(56.0/255.0))
	g = clamp01(g + glow*(189.0/255.0))
	b = clamp01(b + glow*(248.0/255.0))

	// Outer rim stroke (#38BDF8 top -> #0EA5E9 bottom)
	if d > -border {
		br := lerp(56.0/255.0, 14.0/255.0, t)
		bg := lerp(189.0/255.0, 165.0/255.0, t)
		bb := lerp(248.0/255.0, 233.0/255.0, t)
		return br, bg, bb, 1.0
	}

	// Terminal prompt >_
	d1 := segDist(u, v, chevX1, chevY1, chevX2, chevY2)
	d2 := segDist(u, v, chevX2, chevY2, chevX1, chevY3)
	d3 := segDist(u, v, undX1, undY, undX2, undY)
	dg := math.Min(d1, math.Min(d2, d3))

	// Soft emerald halo around glyph
	if dg < strokeR*2.4 {
		halo := (1.0 - dg/(strokeR*2.4))
		halo = halo * halo * 0.22
		r = lerp(r, 74.0/255.0, halo)
		g = lerp(g, 222.0/255.0, halo)
		b = lerp(b, 128.0/255.0, halo)
	}

	if dg <= strokeR {
		// Bright emerald (#4ADE80) with slight mint highlight toward top
		gt := clamp01((v - chevY1) / (chevY3 - chevY1))
		r = lerp(110.0/255.0, 52.0/255.0, gt)
		g = lerp(242.0/255.0, 211.0/255.0, gt)
		b = lerp(164.0/255.0, 153.0/255.0, gt)
	}

	return r, g, b, a
}

func roundedRectSDF(px, py, x, y, w, h, r float64) float64 {
	cx := x + w/2
	cy := y + h/2
	hx := w/2 - r
	hy := h/2 - r
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	ox := math.Max(dx, 0)
	oy := math.Max(dy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
}

func segDist(px, py, x1, y1, x2, y2 float64) float64 {
	dx := x2 - x1
	dy := y2 - y1
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return math.Hypot(px-x1, py-y1)
	}
	t := ((px-x1)*dx + (py-y1)*dy) / lenSq
	t = clamp01(t)
	return math.Hypot(px-(x1+t*dx), py-(y1+t*dy))
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

// encodeDIB encodes an NRGBA image as a 32-bit BGRA Windows ICON DIB
// (BITMAPINFOHEADER + bottom-up BGRA XOR bitmap + 1-bpp AND mask).
func encodeDIB(img *image.NRGBA) []byte {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	andRowBytes := ((w + 31) / 32) * 4
	xorBytes := w * h * 4
	andBytes := andRowBytes * h

	var buf bytes.Buffer
	buf.Grow(40 + xorBytes + andBytes)

	// BITMAPINFOHEADER (40 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))       // biSize
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))         // biWidth
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))       // biHeight (XOR + AND)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))        // biPlanes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))       // biBitCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))        // biCompression (BI_RGB)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(xorBytes)) // biSizeImage
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))         // biXPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))         // biYPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))        // biClrUsed
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))        // biClrImportant

	// XOR bitmap: bottom-up BGRA
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			buf.WriteByte(c.B)
			buf.WriteByte(c.G)
			buf.WriteByte(c.R)
			buf.WriteByte(c.A)
		}
	}

	// AND mask: bottom-up 1-bpp (1 = transparent, 0 = opaque)
	row := make([]byte, andRowBytes)
	for y := h - 1; y >= 0; y-- {
		for i := range row {
			row[i] = 0
		}
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A == 0 {
				row[x/8] |= 1 << uint(7-(x%8))
			}
		}
		buf.Write(row)
	}

	return buf.Bytes()
}

func buildICO(icons []iconImage) []byte {
	var buf bytes.Buffer
	// ICONDIR (6 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(icons)))

	offset := uint32(6 + 16*len(icons))
	for _, ic := range icons {
		dim := uint8(ic.size)
		if ic.size >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)                                                // bWidth
		buf.WriteByte(dim)                                                // bHeight
		buf.WriteByte(0)                                                  // bColorCount
		buf.WriteByte(0)                                                  // bReserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))            // wPlanes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))           // wBitCount
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(ic.data))) // dwBytesInRes
		_ = binary.Write(&buf, binary.LittleEndian, offset)               // dwImageOffset
		offset += uint32(len(ic.data))
	}
	for _, ic := range icons {
		buf.Write(ic.data)
	}
	return buf.Bytes()
}

// buildSYSO creates a Windows COFF object (.syso) containing a .rsrc section
// with RT_ICON (3) and RT_GROUP_ICON (14) so `go build` embeds the application icon.
func buildSYSO(icons []iconImage, arch string) ([]byte, error) {
	var machine uint16
	var relocType uint16
	switch arch {
	case "amd64":
		machine = 0x8664   // IMAGE_FILE_MACHINE_AMD64
		relocType = 0x0003 // IMAGE_REL_AMD64_ADDR32NB
	case "386":
		machine = 0x014c   // IMAGE_FILE_MACHINE_I386
		relocType = 0x0007 // IMAGE_REL_I386_DIR32NB
	case "arm64":
		machine = 0xaa64   // IMAGE_FILE_MACHINE_ARM64
		relocType = 0x0002 // IMAGE_REL_ARM64_ADDR32NB
	default:
		return nil, fmt.Errorf("unsupported arch %q", arch)
	}

	// Build GRPICONDIR payload for RT_GROUP_ICON (ID=1)
	var grp bytes.Buffer
	_ = binary.Write(&grp, binary.LittleEndian, uint16(0))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(len(icons)))
	for i, ic := range icons {
		dim := uint8(ic.size)
		if ic.size >= 256 {
			dim = 0
		}
		grp.WriteByte(dim)
		grp.WriteByte(dim)
		grp.WriteByte(0)
		grp.WriteByte(0)
		_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
		_ = binary.Write(&grp, binary.LittleEndian, uint16(32))
		_ = binary.Write(&grp, binary.LittleEndian, uint32(len(ic.data)))
		_ = binary.Write(&grp, binary.LittleEndian, uint16(i+1)) // RT_ICON resource ID
	}
	grpData := grp.Bytes()

	// Layout of .rsrc section:
	// 1. Root directory (2 entries: RT_ICON=3, RT_GROUP_ICON=14)
	// 2. Type dir for RT_ICON (N entries: ID=1..N)
	// 3. Type dir for RT_GROUP_ICON (1 entry: ID=1)
	// 4. Language dirs: N for RT_ICON + 1 for RT_GROUP_ICON (each 1 entry: 0x0409)
	// 5. IMAGE_RESOURCE_DATA_ENTRY structs: N for RT_ICON + 1 for RT_GROUP_ICON
	// 6. Raw payloads (4-byte aligned): N icon payloads + 1 group icon payload
	const (
		dirHdrSize   = 16
		dirEntrySize = 8
		dataEntrySz  = 16
		langID       = 0x0409
		subdirFlag   = uint32(0x80000000)
	)
	n := len(icons)
	rootOff := uint32(0)
	rootSize := uint32(dirHdrSize + 2*dirEntrySize)

	rtIconDirOff := rootOff + rootSize
	rtIconDirSize := uint32(dirHdrSize + n*dirEntrySize)

	rtGroupDirOff := rtIconDirOff + rtIconDirSize
	rtGroupDirSize := uint32(dirHdrSize + 1*dirEntrySize)

	langDirsOff := rtGroupDirOff + rtGroupDirSize
	langDirSize := uint32(dirHdrSize + 1*dirEntrySize)
	totalLangDirs := uint32(n + 1)

	dataEntriesOff := langDirsOff + totalLangDirs*langDirSize
	payloadsOff := align4(dataEntriesOff + uint32(n+1)*dataEntrySz)

	// Compute payload offsets
	payloadOffs := make([]uint32, n+1)
	cur := payloadsOff
	for i := 0; i < n; i++ {
		payloadOffs[i] = cur
		cur = align4(cur + uint32(len(icons[i].data)))
	}
	payloadOffs[n] = cur
	rsrcSize := align4(cur + uint32(len(grpData)))

	var rsrc bytes.Buffer
	rsrc.Grow(int(rsrcSize))

	writeDir := func(idEntries [][2]uint32) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // Characteristics
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // TimeDateStamp
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MajorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MinorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(len(idEntries)))
		for _, e := range idEntries {
			_ = binary.Write(&rsrc, binary.LittleEndian, e[0])
			_ = binary.Write(&rsrc, binary.LittleEndian, e[1])
		}
	}

	// 1. Root directory (IDs sorted ascending: 3 then 14)
	writeDir([][2]uint32{
		{3, subdirFlag | rtIconDirOff},
		{14, subdirFlag | rtGroupDirOff},
	})

	// 2. RT_ICON directory (IDs 1..N)
	iconEntries := make([][2]uint32, n)
	for i := 0; i < n; i++ {
		iconEntries[i] = [2]uint32{uint32(i + 1), subdirFlag | (langDirsOff + uint32(i)*langDirSize)}
	}
	writeDir(iconEntries)

	// 3. RT_GROUP_ICON directory (ID 1)
	writeDir([][2]uint32{
		{1, subdirFlag | (langDirsOff + uint32(n)*langDirSize)},
	})

	// 4. Language directories
	for i := 0; i < n+1; i++ {
		writeDir([][2]uint32{
			{langID, dataEntriesOff + uint32(i)*dataEntrySz},
		})
	}

	// 5. Data entries & relocations
	relocOffsets := make([]uint32, 0, n+1)
	writeDataEntry := func(dataOff, size uint32) {
		relocOffsets = append(relocOffsets, uint32(rsrc.Len()))
		_ = binary.Write(&rsrc, binary.LittleEndian, dataOff) // OffsetToData (relocated via ADDR32NB)
		_ = binary.Write(&rsrc, binary.LittleEndian, size)    // Size
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
	}
	for i := 0; i < n; i++ {
		writeDataEntry(payloadOffs[i], uint32(len(icons[i].data)))
	}
	writeDataEntry(payloadOffs[n], uint32(len(grpData)))

	// 6. Payloads
	padTo := func(target uint32) {
		for uint32(rsrc.Len()) < target {
			rsrc.WriteByte(0)
		}
	}
	for i := 0; i < n; i++ {
		padTo(payloadOffs[i])
		rsrc.Write(icons[i].data)
	}
	padTo(payloadOffs[n])
	rsrc.Write(grpData)
	padTo(rsrcSize)

	// Assemble COFF object
	const (
		coffHdrSize = 20
		secHdrSize  = 40
		relocSize   = 10
	)
	rawDataPtr := uint32(coffHdrSize + secHdrSize)
	relocsPtr := rawDataPtr + uint32(rsrc.Len())
	symTablePtr := relocsPtr + uint32(len(relocOffsets)*relocSize)

	var out bytes.Buffer
	// COFF File Header (20 bytes)
	_ = binary.Write(&out, binary.LittleEndian, machine)
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))   // NumberOfSections
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))   // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, symTablePtr) // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))   // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))   // SizeOfOptionalHeader
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))   // Characteristics

	// Section Header ".rsrc" (40 bytes)
	var secName [8]byte
	copy(secName[:], ".rsrc")
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                 // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                 // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, uint32(rsrc.Len()))        // SizeOfRawData
	_ = binary.Write(&out, binary.LittleEndian, rawDataPtr)                // PointerToRawData
	_ = binary.Write(&out, binary.LittleEndian, relocsPtr)                 // PointerToRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                 // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(relocOffsets))) // NumberOfRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                 // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040))        // INITIALIZED_DATA | MEM_READ

	// Section Raw Data
	out.Write(rsrc.Bytes())

	// Relocations
	for _, off := range relocOffsets {
		_ = binary.Write(&out, binary.LittleEndian, off)       // VirtualAddress
		_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // SymbolTableIndex (.rsrc)
		_ = binary.Write(&out, binary.LittleEndian, relocType) // Type
	}

	// Symbol Table: 1 symbol for ".rsrc" (18 bytes)
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&out, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // Type
	out.WriteByte(3)                                       // StorageClass: IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                                       // NumberOfAuxSymbols

	// String Table (4 bytes: empty table size = 4)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))

	return out.Bytes(), nil
}

func align4(v uint32) uint32 {
	return (v + 3) &^ 3
}
