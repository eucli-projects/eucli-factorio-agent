package render

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"
	"strconv"
	"strings"
)

const (
	headerBarHeight  = 24
	coordLeftMargin  = 40
	coordTopMargin   = 20
	plainMargin      = 8
	rightEdgePadding = 10
	legendRowHeight  = 16
	legendPaddingY   = 8
)

type renderLayout struct {
	opts    ResolvedOptions
	mapX    int
	mapY    int
	mapW    int
	mapH    int
	canvasW int
	canvasH int
	legendY int
}

// RenderSchematicPNG renders a structured VisualScene into a deterministic, high-clarity
// top-down engineering PNG using pure Go stdlib.
func RenderSchematicPNG(scene VisualScene, opts Options) ([]byte, int, int, error) {
	if scene.Width <= 0 || scene.Height <= 0 || scene.Width > MaxSceneTiles || scene.Height > MaxSceneTiles {
		return nil, 0, 0, fmt.Errorf("invalid visual scene dimensions %dx%d (must be 1..%d)", scene.Width, scene.Height, MaxSceneTiles)
	}
	resolved := ResolveOptions(opts)
	lay := computeLayout(scene, resolved)

	img := image.NewRGBA(image.Rect(0, 0, lay.canvasW, lay.canvasH))
	fillRect(img, 0, 0, lay.canvasW, lay.canvasH, colCanvasBg)

	drawHeader(img, scene, lay)
	drawTerrainTiles(img, scene, lay)
	if resolved.ShowGrid {
		drawTileGrid(img, scene, lay)
	}
	drawReservedSlots(img, scene, lay)
	drawEntities(img, scene, lay)
	drawActors(img, scene, lay)
	strokeRect(img, lay.mapX-1, lay.mapY-1, lay.mapW+2, lay.mapH+2, colViewportRim)

	if resolved.ShowCoords {
		drawCoordinateRulers(img, scene, lay)
	}
	if resolved.ShowLegend {
		drawLegendBar(img, lay)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, fmt.Errorf("encode schematic PNG: %w", err)
	}
	return buf.Bytes(), lay.canvasW, lay.canvasH, nil
}

func computeLayout(scene VisualScene, resolved ResolvedOptions) renderLayout {
	leftMargin := plainMargin
	topRuler := plainMargin
	if resolved.ShowCoords {
		leftMargin = coordLeftMargin
		topRuler = coordTopMargin
	}
	mapW := scene.Width * resolved.TilePixels
	mapH := scene.Height * resolved.TilePixels
	canvasW := leftMargin + mapW + rightEdgePadding
	mapY := headerBarHeight + topRuler
	legendY := mapY + mapH + plainMargin

	legendH := 0
	if resolved.ShowLegend {
		rows := countLegendRows(canvasW - plainMargin*2)
		legendH = rows*legendRowHeight + legendPaddingY
	}
	canvasH := legendY + legendH + plainMargin
	return renderLayout{
		opts:    resolved,
		mapX:    leftMargin,
		mapY:    mapY,
		mapW:    mapW,
		mapH:    mapH,
		canvasW: canvasW,
		canvasH: canvasH,
		legendY: legendY,
	}
}

func drawHeader(img *image.RGBA, scene VisualScene, lay renderLayout) {
	fillRect(img, 0, 0, lay.canvasW, headerBarHeight, colHeaderBg)
	surface := strings.TrimSpace(scene.Surface)
	if surface == "" {
		surface = "nauvis"
	}
	header := fmt.Sprintf("%s  t:%d  c:(%.0f,%.0f)  %dx%d",
		surface, scene.AsOfTick, scene.Center.X, scene.Center.Y, scene.Width, scene.Height)
	maxChars := maxInt(8, (lay.canvasW-16)/glyphAdvance)
	if len(header) > maxChars {
		header = header[:maxChars]
	}
	drawText(img, 8, (headerBarHeight-glyphHeight)/2, header, 1, colHeaderText)
}

func drawTerrainTiles(img *image.RGBA, scene VisualScene, lay renderLayout) {
	tp := lay.opts.TilePixels
	for row := 0; row < scene.Height; row++ {
		line := ""
		if row < len(scene.Tiles) {
			line = scene.Tiles[row]
		}
		py := lay.mapY + row*tp
		for col := 0; col < scene.Width; col++ {
			ch := byte('.')
			if col < len(line) {
				ch = line[col]
			}
			px := lay.mapX + col*tp
			drawSingleTile(img, px, py, tp, ch)
		}
	}
}

func drawSingleTile(img *image.RGBA, px, py, tp int, ch byte) {
	switch ch {
	case '~':
		fillRect(img, px, py, tp, tp, colTileWater)
		if tp >= 12 {
			fillRect(img, px+2, py+tp/3, maxInt(2, tp/2), 1, colTileWave)
			fillRect(img, px+tp/3, py+(2*tp)/3, maxInt(2, tp/2), 1, colTileWave)
		}
	case '?':
		fillRect(img, px, py, tp, tp, colTileFog)
		for d := 0; d < tp; d += 4 {
			drawLine(img, px+d, py, px, py+d, colTileFogHatch)
			drawLine(img, px+tp-1, py+d, px+d, py+tp-1, colTileFogHatch)
		}
	case 'R':
		fillRect(img, px, py, tp, tp, colTileGround)
		step := maxInt(4, tp/3)
		for oy := 3; oy < tp-2; oy += step {
			for ox := 3; ox < tp-2; ox += step {
				fillRect(img, px+ox, py+oy, 2, 2, colTileOreDot)
			}
		}
	case 'T':
		fillRect(img, px, py, tp, tp, colTileNatural)
		fillCircle(img, px+tp/2, py+tp/2, maxInt(2, tp/4), colTileTreeDot)
	default:
		fillRect(img, px, py, tp, tp, colTileGround)
	}
}

func drawTileGrid(img *image.RGBA, scene VisualScene, lay renderLayout) {
	tp := lay.opts.TilePixels
	for col := 1; col < scene.Width; col++ {
		wx := scene.Origin.X + col
		colLine := colGridMinor
		if wx%5 == 0 {
			colLine = colGridMajor
		}
		x := lay.mapX + col*tp
		fillRect(img, x, lay.mapY, 1, lay.mapH, colLine)
	}
	for row := 1; row < scene.Height; row++ {
		wy := scene.Origin.Y + row
		colLine := colGridMinor
		if wy%5 == 0 {
			colLine = colGridMajor
		}
		y := lay.mapY + row*tp
		fillRect(img, lay.mapX, y, lay.mapW, 1, colLine)
	}
}

func drawReservedSlots(img *image.RGBA, scene VisualScene, lay renderLayout) {
	tp := lay.opts.TilePixels
	inset := maxInt(2, tp/5)
	size := maxInt(4, tp-inset*2)
	for _, slot := range scene.ReservedSlots {
		col := slot.X - scene.Origin.X
		row := slot.Y - scene.Origin.Y
		if col < 0 || col >= scene.Width || row < 0 || row >= scene.Height {
			continue
		}
		c := colSlotDrop
		if slot.Kind == "pickup" {
			c = colSlotPickup
		}
		px := lay.mapX + col*tp + inset
		py := lay.mapY + row*tp + inset
		strokeRect(img, px, py, size, size, c)
	}
}

func drawEntities(img *image.RGBA, scene VisualScene, lay renderLayout) {
	tp := float64(lay.opts.TilePixels)
	ox, oy := float64(scene.Origin.X), float64(scene.Origin.Y)

	for _, e := range scene.Entities {
		style, ok := categoryStyles[e.Category]
		if !ok {
			style = categoryStyles["other"]
		}
		x1, y1, x2, y2 := resolveEntityRect(e, ox, oy, tp, lay)
		w, h := x2-x1, y2-y1
		if w <= 1 || h <= 1 {
			continue
		}

		fillRect(img, x1, y1, w, h, style.fill)
		if style.ghost {
			drawDashedRect(img, x1, y1, w, h, 3, style.border)
		} else {
			strokeRect(img, x1, y1, w, h, style.border)
		}

		if style.oriented {
			radius := minInt(w, h)/2 - 2
			drawDirectionArrow(img, x1+w/2, y1+h/2, minInt(radius, 9), e.Direction, colArrowLight)
		}
		if e.Status != "" {
			dotX := maxInt(x1+3, x2-4)
			dotY := minInt(y2-3, y1+4)
			fillCircle(img, dotX, dotY, 3, colProblemHalo)
			fillCircle(img, dotX, dotY, 2, colProblemDot)
		}
	}
}

func resolveEntityRect(e SceneEntity, ox, oy, tp float64, lay renderLayout) (int, int, int, int) {
	bx1, by1, bx2, by2 := e.Box.X1, e.Box.Y1, e.Box.X2, e.Box.Y2
	if bx2 <= bx1 || by2 <= by1 {
		bx1, bx2 = e.Position.X-0.4, e.Position.X+0.4
		by1, by2 = e.Position.Y-0.4, e.Position.Y+0.4
	}
	px1 := lay.mapX + int(math.Round((bx1-ox)*tp))
	py1 := lay.mapY + int(math.Round((by1-oy)*tp))
	px2 := lay.mapX + int(math.Round((bx2-ox)*tp))
	py2 := lay.mapY + int(math.Round((by2-oy)*tp))

	px1 = maxInt(lay.mapX+1, minInt(px1, lay.mapX+lay.mapW-1))
	py1 = maxInt(lay.mapY+1, minInt(py1, lay.mapY+lay.mapH-1))
	px2 = maxInt(px1, minInt(px2, lay.mapX+lay.mapW-1))
	py2 = maxInt(py1, minInt(py2, lay.mapY+lay.mapH-1))
	return px1, py1, px2, py2
}

func drawActors(img *image.RGBA, scene VisualScene, lay renderLayout) {
	tp := float64(lay.opts.TilePixels)
	ox, oy := float64(scene.Origin.X), float64(scene.Origin.Y)
	rOuter := maxInt(5, lay.opts.TilePixels/3)
	rInner := maxInt(3, rOuter-2)

	for _, actor := range scene.Actors {
		ax := lay.mapX + int(math.Round((actor.Position.X-ox)*tp))
		ay := lay.mapY + int(math.Round((actor.Position.Y-oy)*tp))
		if ax < lay.mapX || ax >= lay.mapX+lay.mapW || ay < lay.mapY || ay >= lay.mapY+lay.mapH {
			continue
		}
		drawCircleOutline(img, ax, ay, rOuter, colActorOuter)
		fillCircle(img, ax, ay, rInner, colActorInner)
		drawLine(img, ax-rOuter-2, ay, ax-rOuter+1, ay, colActorOuter)
		drawLine(img, ax+rOuter-1, ay, ax+rOuter+2, ay, colActorOuter)
		drawLine(img, ax, ay-rOuter-2, ax, ay-rOuter+1, colActorOuter)
		drawLine(img, ax, ay+rOuter-1, ax, ay+rOuter+2, colActorOuter)

		label := resolveActorRenderLabel(actor)
		if label == "" {
			continue
		}
		tw := measureTextWidth(label, 1)
		lx := maxInt(lay.mapX+2, minInt(ax-tw/2, lay.mapX+lay.mapW-tw-4))
		ly := ay - rOuter - glyphHeight - 4
		if ly < lay.mapY+2 {
			ly = minInt(lay.mapY+lay.mapH-glyphHeight-3, ay+rOuter+3)
		}
		fillRect(img, lx-2, ly-1, tw+4, glyphHeight+2, colActorPill)
		drawText(img, lx, ly, label, 1, colActorInner)
	}
}

func resolveActorRenderLabel(actor SceneActor) string {
	if dn := strings.TrimSpace(actor.DisplayName); dn != "" && isPrintableASCII(dn) {
		return dn
	}
	return strings.TrimSpace(actor.ActorID)
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func drawCoordinateRulers(img *image.RGBA, scene VisualScene, lay renderLayout) {
	tp := lay.opts.TilePixels
	maxXLabel := maxInt(len(strconv.Itoa(scene.Origin.X)), len(strconv.Itoa(scene.Origin.X+scene.Width)))
	xStride := chooseRulerStride(tp, maxXLabel*glyphAdvance+6)
	yStride := chooseRulerStride(tp, glyphHeight+5)

	for col := 0; col < scene.Width; col++ {
		wx := scene.Origin.X + col
		cx := lay.mapX + col*tp + tp/2
		if wx%xStride != 0 {
			fillRect(img, cx, lay.mapY-3, 1, 2, colRulerTick)
			continue
		}
		fillRect(img, cx, lay.mapY-5, 1, 4, colRulerText)
		lbl := strconv.Itoa(wx)
		tw := measureTextWidth(lbl, 1)
		tx := maxInt(lay.mapX, minInt(cx-tw/2, lay.canvasW-tw-2))
		drawText(img, tx, lay.mapY-5-glyphHeight-2, lbl, 1, colRulerText)
	}

	for row := 0; row < scene.Height; row++ {
		wy := scene.Origin.Y + row
		cy := lay.mapY + row*tp + tp/2
		if wy%yStride != 0 {
			fillRect(img, lay.mapX-3, cy, 2, 1, colRulerTick)
			continue
		}
		fillRect(img, lay.mapX-5, cy, 4, 1, colRulerText)
		lbl := strconv.Itoa(wy)
		tw := measureTextWidth(lbl, 1)
		tx := maxInt(2, lay.mapX-7-tw)
		drawText(img, tx, cy-glyphHeight/2, lbl, 1, colRulerText)
	}
}

func chooseRulerStride(tilePx, minSpacing int) int {
	for _, stride := range []int{1, 2, 5, 10, 16} {
		if stride*tilePx >= minSpacing {
			return stride
		}
	}
	return 16
}

func countLegendRows(usableWidth int) int {
	if usableWidth <= 0 {
		return 1
	}
	rows := 1
	x := 0
	for _, item := range legendItems {
		itemW := 10 + measureTextWidth(item.label, 1) + 10
		if x > 0 && x+itemW > usableWidth {
			rows++
			x = 0
		}
		x += itemW
	}
	return rows
}

func drawLegendBar(img *image.RGBA, lay renderLayout) {
	usableW := lay.canvasW - plainMargin*2
	x := plainMargin
	y := lay.legendY + 2
	for _, item := range legendItems {
		itemW := 10 + measureTextWidth(item.label, 1) + 10
		if x > plainMargin && (x-plainMargin)+itemW > usableW {
			x = plainMargin
			y += legendRowHeight
		}
		fillRect(img, x, y, 8, 8, item.col)
		strokeRect(img, x, y, 8, 8, colViewportRim)
		drawText(img, x+11, y+1, item.label, 1, colRulerText)
		x += itemW
	}
}
