package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"math"
	"time"
)

type identiconShapeFunc func(u, v, n, h int) bool

type identiconTile struct {
	shape  int
	rot    int
	invert bool
}

type identiconSpec struct {
	tiles   [identiconOrbitCount]identiconTile
	palette color.Palette
}

const (
	identiconAlphaOpaque = 255
	identiconBgLight     = 0.93
	identiconBgSat       = 0.20
	identiconByteMax     = 255.0
	identiconByteShift   = 8
	identiconGridCells   = 4
	identiconHalfDiv     = 2
	identiconHueHalf     = 0.5
	identiconHueScale    = 65536.0
	identiconHueSix      = 6.0
	identiconHueSixth    = 1.0 / 6.0
	identiconHueThird    = 1.0 / 3.0
	identiconHueTwoThird = 2.0 / 3.0
	identiconInvertBit   = 0x04
	identiconLightDouble = 2.0
	identiconLightMin    = 0.32
	identiconLightSpan   = 0.20
	identiconOrbitCount  = 4
	identiconPaletteSize = identiconSubPixels + 1
	identiconPixelStride = identiconSubStep * identiconSubGrid
	identiconRot90       = 1
	identiconRot180      = 2
	identiconRot270      = 3
	identiconRotMask     = 0x03
	identiconSatMin      = 0.50
	identiconSatSpan     = 0.30
	identiconSeedHueHi   = 0
	identiconSeedHueLo   = 1
	identiconSeedLight   = 3
	identiconSeedSat     = 2
	identiconSeedTiles   = 4
	identiconSubGrid     = 4
	identiconSubPixels   = identiconSubGrid * identiconSubGrid
	identiconSubStep     = 2
	identiconTileStride  = 2
)

var identiconShapes = [...]identiconShapeFunc{
	identiconShapeRightTriangle,
	identiconShapeCenterTriangle,
	identiconShapeHalfBar,
	identiconShapeDiamond,
	identiconShapeSlopeWedge,
	identiconShapeCheckerQuarters,
	identiconShapeParallelogram,
	identiconShapeQuarterSquare,
	identiconShapeHourglass,
	identiconShapeSawtooth,
	identiconShapeDiagonalDart,
	identiconShapeCenterSquare,
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}

	return x
}

func identiconShapeRightTriangle(u, v, n, _ int) bool {
	return u+v < n
}

func identiconShapeCenterTriangle(u, v, n, _ int) bool {
	return identiconSubStep*u >= v && identiconSubStep*(n-u) >= v
}

func identiconShapeHalfBar(_, v, _, h int) bool {
	return v < h
}

func identiconShapeDiamond(u, v, _, h int) bool {
	return absInt(u-h)+absInt(v-h) < h
}

func identiconShapeSlopeWedge(u, v, n, _ int) bool {
	return u+identiconSubStep*v < n
}

func identiconShapeCheckerQuarters(u, v, _, h int) bool {
	return (u < h) == (v < h)
}

func identiconShapeParallelogram(u, v, n, _ int) bool {
	d := identiconSubStep*u - v

	return d >= 0 && d < n
}

func identiconShapeQuarterSquare(u, v, _, h int) bool {
	return u < h && v < h
}

func identiconShapeHourglass(u, v, _, h int) bool {
	return absInt(u-h) < absInt(v-h)
}

func identiconShapeSawtooth(u, v, _, h int) bool {
	tooth := u
	if tooth >= h {
		tooth -= h
	}

	return identiconSubStep*tooth < v
}

func identiconShapeDiagonalDart(u, v, n, h int) bool {
	return identiconSubStep*v >= u && identiconSubStep*u >= v && u+v <= n+h
}

func identiconShapeCenterSquare(u, v, _, h int) bool {
	return identiconSubStep*absInt(u-h) < h && identiconSubStep*absInt(v-h) < h
}

func hueToChannel(p, q, t float64) float64 {
	if t < 0 {
		t++
	}

	if t > 1 {
		t--
	}

	switch {
	case t < identiconHueSixth:
		return p + (q-p)*identiconHueSix*t
	case t < identiconHueHalf:
		return q
	case t < identiconHueTwoThird:
		return p + (q-p)*(identiconHueTwoThird-t)*identiconHueSix
	default:
		return p
	}
}

func clampUnit(v float64) float64 {
	return min(1, max(0, v))
}

func hslToRGBA(h, s, l float64) color.RGBA {
	var q float64
	if l < identiconHueHalf {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}

	p := identiconLightDouble*l - q
	r := clampUnit(hueToChannel(p, q, h+identiconHueThird))
	g := clampUnit(hueToChannel(p, q, h))
	b := clampUnit(hueToChannel(p, q, h-identiconHueThird))

	return color.RGBA{
		R: uint8(math.Round(r * identiconByteMax)),
		G: uint8(math.Round(g * identiconByteMax)),
		B: uint8(math.Round(b * identiconByteMax)),
		A: identiconAlphaOpaque,
	}
}

func blendChannel(bg, fg uint8, step int) uint8 {
	ratio := float64(step) / identiconSubPixels
	val := float64(bg)*(1-ratio) + float64(fg)*ratio

	return uint8(math.Round(val))
}

func buildIdenticonPalette(bg, fg color.RGBA) color.Palette {
	pal := make(color.Palette, identiconPaletteSize)
	for step := range identiconPaletteSize {
		pal[step] = color.RGBA{
			R: blendChannel(bg.R, fg.R, step),
			G: blendChannel(bg.G, fg.G, step),
			B: blendChannel(bg.B, fg.B, step),
			A: identiconAlphaOpaque,
		}
	}

	return pal
}

func deriveIdenticonSpec(hash string) identiconSpec {
	seed := sha256.Sum256([]byte(hash))
	hueRaw := uint16(seed[identiconSeedHueHi])<<identiconByteShift | uint16(seed[identiconSeedHueLo])
	hue := float64(hueRaw) / identiconHueScale
	sat := identiconSatMin + (float64(seed[identiconSeedSat])/identiconByteMax)*identiconSatSpan
	light := identiconLightMin + (float64(seed[identiconSeedLight])/identiconByteMax)*identiconLightSpan

	fg := hslToRGBA(hue, sat, light)
	bg := hslToRGBA(hue, identiconBgSat, identiconBgLight)

	var spec identiconSpec
	spec.palette = buildIdenticonPalette(bg, fg)
	for i := range identiconOrbitCount {
		offset := identiconSeedTiles + i*identiconTileStride
		orient := seed[offset+1]
		spec.tiles[i] = identiconTile{
			shape:  int(seed[offset]) % len(identiconShapes),
			rot:    int(orient & identiconRotMask),
			invert: (orient & identiconInvertBit) != 0,
		}
	}

	return spec
}

func foldIdenticonQuadrant(gx, gy, halfSpan, totalSpan int) (int, int) {
	if gx < halfSpan {
		if gy < halfSpan {
			return gx, gy
		}

		return totalSpan - gy, gx
	}

	if gy < halfSpan {
		return gy, totalSpan - gx
	}

	return totalSpan - gx, totalSpan - gy
}

func rotateIdenticonCellCoords(lx, ly, cellSpan, rot int) (int, int) {
	switch rot {
	case identiconRot90:
		return ly, cellSpan - lx
	case identiconRot180:
		return cellSpan - lx, cellSpan - ly
	case identiconRot270:
		return cellSpan - ly, lx
	default:
		return lx, ly
	}
}

func sampleIdenticonSubpixel(spec *identiconSpec, gx, gy, dim int) bool {
	cellSpan := identiconSubStep * dim
	halfSpan := identiconSubStep * cellSpan
	totalSpan := identiconGridCells * cellSpan

	qx, qy := foldIdenticonQuadrant(gx, gy, halfSpan, totalSpan)
	col := 0
	lx := qx
	if lx >= cellSpan {
		col = 1
		lx -= cellSpan
	}

	row := 0
	ly := qy
	if ly >= cellSpan {
		row = 1
		ly -= cellSpan
	}

	tile := spec.tiles[row*identiconSubStep+col]
	u, v := rotateIdenticonCellCoords(lx, ly, cellSpan, tile.rot)
	filled := identiconShapes[tile.shape](u, v, cellSpan, dim)

	return filled != tile.invert
}

func sampleIdenticonPixel(spec *identiconSpec, px, py, dim int) uint8 {
	baseX := identiconPixelStride*px + 1
	baseY := identiconPixelStride*py + 1

	var fgHits uint8
	for sy := range identiconSubGrid {
		gy := baseY + identiconSubStep*sy
		for sx := range identiconSubGrid {
			if sampleIdenticonSubpixel(spec, baseX+identiconSubStep*sx, gy, dim) {
				fgHits++
			}
		}
	}

	return fgHits
}

func setSymmetricIdenticonPixel(img *image.Paletted, x, y, dim int, idx uint8) {
	last := dim - 1
	stride := img.Stride
	img.Pix[y*stride+x] = idx
	img.Pix[x*stride+(last-y)] = idx
	img.Pix[(last-y)*stride+(last-x)] = idx
	img.Pix[(last-x)*stride+y] = idx
}

func generateIdenticonImage(hash string, size int) *image.Paletted {
	dim := normalizeBlankSize(size)
	spec := deriveIdenticonSpec(hash)
	img := image.NewPaletted(image.Rect(0, 0, dim, dim), spec.palette)

	halfDim := (dim + 1) / identiconHalfDiv
	for y := range halfDim {
		for x := range halfDim {
			idx := sampleIdenticonPixel(&spec, x, y, dim)
			setSymmetricIdenticonPixel(img, x, y, dim, idx)
		}
	}

	return img
}

func generateIdenticonPNG(hash string, size int) ([]byte, error) {
	return encodeAvatar(generateIdenticonImage(hash, size), formatPNG)
}

func renderIdenticonBytes(ctx context.Context, hash string, size int, now time.Time) (cacheItem, error) {
	select {
	case renderSem <- struct{}{}:
		defer func() { <-renderSem }()
	case <-ctx.Done():
		return cacheItem{}, errRenderBusy
	}

	encoded, err := generateIdenticonPNG(hash, size)
	if err != nil {
		return cacheItem{}, errors.New(err.Error() + " while encoding identicon avatar")
	}

	return newRenderedCacheItem(encoded, formatPNG, time.Time{}, now), nil
}

func renderIdenticonAvatar(ctx context.Context, hash string, size int) (cacheItem, error) {
	dim := normalizeBlankSize(size)
	key := cacheKey{hash: hash, size: dim, defaultParam: defaultParamIdenticon}

	return renderAndCacheWith(ctx, key, func(renderCtx context.Context, now time.Time) (cacheItem, error) {
		return renderIdenticonBytes(renderCtx, hash, dim, now)
	})
}
