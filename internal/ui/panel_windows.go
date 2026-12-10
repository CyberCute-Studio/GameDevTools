//go:build windows

package ui

import (
	"image"

	"golang.org/x/sys/windows"
)

const (
	// ssOwnerDraw makes a static control ask its parent to draw it
	// (WM_DRAWITEM), which ThemeMessage answers for the package's panels and
	// image views.
	ssOwnerDraw = 0x0000000d
	odtStatic   = 5
)

// Panel is a surface laid over the controls that scroll beneath it, such as
// the band the main window pins its primary action on (APP-009): it is drawn
// in the surface behind it with a divider along its bottom edge, and takes
// the pointer, so a click on it never reaches a control it covers. A panel
// covers its siblings only while it is above them in the z-order, which the
// caller arranges; every control the package creates clips its drawing to the
// siblings above it (WS_CLIPSIBLINGS), so nothing beneath draws over a panel.
// It has no text and is no tab stop.
type Panel struct {
	Control
}

// NewPanel creates a panel, shown, at no size until it is moved.
func NewPanel(parent windows.Handle) (*Panel, error) {
	hwnd, err := createControl(parent, "STATIC", "", wsChild|wsVisible|ssOwnerDraw|ssNoPrefix, 0, 0)
	if err != nil {
		return nil, err
	}
	themeControl(hwnd, &themedControl{role: rolePanel})
	return &Panel{Control: Control{hwnd: hwnd}}, nil
}

// drawPanel paints a panel whole: the surface behind it and, along its
// bottom edge, a divider one pixel high at every scale, as the sidebar's is.
func drawPanel(item *themeDrawItem) {
	hwnd := windows.Handle(item.hwndItem)
	buffer, ok := newPaintBuffer(item.hdc, item.rcItem.width(), item.rcItem.height())
	if !ok {
		return
	}
	defer buffer.release()
	c := buffer.canvas
	c.fill(backgroundBehind(hwnd))
	c.fillShape(shape{y: float64(c.height - 1), width: float64(c.width), height: 1}, CurrentPalette().Divider)
	buffer.copyTo(item.hdc, item.rcItem.Left, item.rcItem.Top)
}

// ImageView shows a picture, such as the preview of the selected source image
// (RSZ-051), scaled down to fit inside a field-like frame and centered, or a
// short message in its place, such as why there is no picture. Transparent
// parts of a picture show a checkerboard. Its window text is the picture's
// description or the message, which is what a screen reader reads for it.
type ImageView struct {
	Control
}

// imageView is what an image view shows, which its parent draws.
type imageView struct {
	picture *image.NRGBA
	message string
	// scaled caches the picture scaled to fit the view at its last size,
	// composited over the checkerboard, so a repaint at the same size copies
	// it rather than scaling the picture again.
	scaled                []Color
	scaledWidth           int
	scaledHeight          int
	scaledFor             [2]int32
	scaledCell            int
	scaledFill, scaledAlt Color
}

// imageViews holds every image view's state by its window, guarded by
// themeMutex; the theme's subclass forgets a view once it is destroyed.
var imageViews = map[windows.Handle]*imageView{}

// NewImageView creates an image view showing message.
func NewImageView(parent windows.Handle, message string) (*ImageView, error) {
	hwnd, err := createControl(parent, "STATIC", message, wsChild|wsVisible|ssOwnerDraw|ssNoPrefix, 0, 0)
	if err != nil {
		return nil, err
	}
	themeMutex.Lock()
	imageViews[hwnd] = &imageView{message: message}
	themeMutex.Unlock()
	themeControl(hwnd, &themedControl{role: roleImage})
	return &ImageView{Control: Control{hwnd: hwnd}}, nil
}

// SetPicture shows the picture, which the view keeps and never changes, with
// description as the view's text. A nil picture shows description as a
// message instead, as SetMessage does.
func (v *ImageView) SetPicture(picture *image.NRGBA, description string) {
	themeMutex.Lock()
	if state := imageViews[v.hwnd]; state != nil {
		*state = imageView{picture: picture}
		if picture == nil {
			state.message = description
		}
	}
	themeMutex.Unlock()
	v.Control.SetText(description)
	procInvalidateRect.Call(uintptr(v.hwnd), 0, 0)
}

// SetMessage shows the message instead of a picture.
func (v *ImageView) SetMessage(message string) {
	v.SetPicture(nil, message)
}

// Message returns the message the view shows, or "" while it shows a
// picture.
func (v *ImageView) Message() string {
	themeMutex.Lock()
	defer themeMutex.Unlock()
	if state := imageViews[v.hwnd]; state != nil && state.picture == nil {
		return state.message
	}
	return ""
}

// Picture returns the picture the view shows, or nil.
func (v *ImageView) Picture() *image.NRGBA {
	themeMutex.Lock()
	defer themeMutex.Unlock()
	if state := imageViews[v.hwnd]; state != nil {
		return state.picture
	}
	return nil
}

// forgetImageView drops a destroyed image view's state.
func forgetImageView(hwnd windows.Handle) {
	themeMutex.Lock()
	delete(imageViews, hwnd)
	themeMutex.Unlock()
}

// drawImageView paints an image view whole: its frame, filled as a field is,
// and the picture fitted inside it, or the message centered in muted text.
func drawImageView(item *themeDrawItem) {
	hwnd := windows.Handle(item.hwndItem)
	width, height := item.rcItem.width(), item.rcItem.height()
	buffer, ok := newPaintBuffer(item.hdc, width, height)
	if !ok {
		return
	}
	defer buffer.release()
	p := CurrentPalette()
	c := buffer.canvas
	c.fill(backgroundBehind(hwnd))
	fill, border, line := fieldColors(hwnd, false, false)
	c.filledBox(shape{width: float64(width), height: float64(height), radius: scaleFloat(hwnd, 4)}, fill, border, line)
	padding := scaleFor(hwnd, 6)
	inner := themeRect{Left: padding, Top: padding, Right: width - padding, Bottom: height - padding}
	themeMutex.Lock()
	state := imageViews[hwnd]
	var scaled []Color
	var scaledWidth, scaledHeight int
	message := ""
	if state != nil {
		message = state.message
		if state.picture != nil && inner.width() > 0 && inner.height() > 0 {
			state.fit(inner.width(), inner.height(), scaleFor(hwnd, 6), fill, checkerColor(p, fill))
			scaled, scaledWidth, scaledHeight = state.scaled, state.scaledWidth, state.scaledHeight
		}
	}
	themeMutex.Unlock()
	if scaled != nil {
		left := int(inner.Left) + (int(inner.width())-scaledWidth)/2
		top := int(inner.Top) + (int(inner.height())-scaledHeight)/2
		for y := 0; y < scaledHeight; y++ {
			copy(c.pixels[(top+y)*c.width+left:], scaled[y*scaledWidth:(y+1)*scaledWidth])
		}
	} else {
		buffer.text(message, controlFont(hwnd), p.TextMuted, inner, dtCenter|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
	}
	buffer.copyTo(item.hdc, item.rcItem.Left, item.rcItem.Top)
}

// checkerColor is the second color of the checkerboard transparent parts of
// a picture show, a step from the field's fill toward the text.
func checkerColor(p Palette, fill Color) Color {
	return fill.blend(p.Text, 0.12)
}

// fit scales the view's picture to fit inside width × height pixels, never
// enlarging it, keeping its proportions, and composites it over a
// checkerboard of cell-pixel squares in fill and alt, unless the cache already
// holds that. It is called with themeMutex held.
func (v *imageView) fit(width, height int32, cell int32, fill, alt Color) {
	cell = max(cell, 1)
	if v.scaled != nil && v.scaledFor == [2]int32{width, height} && v.scaledCell == int(cell) && v.scaledFill == fill && v.scaledAlt == alt {
		return
	}
	bounds := v.picture.Bounds()
	sourceWidth, sourceHeight := bounds.Dx(), bounds.Dy()
	targetWidth, targetHeight := fitInside(sourceWidth, sourceHeight, int(width), int(height))
	v.scaled = scalePicture(v.picture, targetWidth, targetHeight, int(cell), fill, alt)
	v.scaledWidth, v.scaledHeight = targetWidth, targetHeight
	v.scaledFor, v.scaledCell, v.scaledFill, v.scaledAlt = [2]int32{width, height}, int(cell), fill, alt
}

// fitInside returns the size a width × height picture is shown at inside a
// box: as it is when it fits, otherwise scaled down uniformly until it does,
// at least one pixel on each side.
func fitInside(width, height, boxWidth, boxHeight int) (int, int) {
	if width <= 0 || height <= 0 || boxWidth <= 0 || boxHeight <= 0 {
		return 0, 0
	}
	if width <= boxWidth && height <= boxHeight {
		return width, height
	}
	// Compare width/boxWidth with height/boxHeight without division.
	if int64(width)*int64(boxHeight) >= int64(height)*int64(boxWidth) {
		return boxWidth, max(1, int((int64(height)*int64(boxWidth)+int64(width)/2)/int64(width)))
	}
	return max(1, int((int64(width)*int64(boxHeight)+int64(height)/2)/int64(height))), boxHeight
}

// scalePicture scales the picture to width × height by averaging the source
// pixels each output pixel covers, weighted by their alpha so transparent
// pixels lend no color, and composites the result over a checkerboard of
// cell-pixel squares in fill and alt, whose top-left square is fill.
func scalePicture(picture *image.NRGBA, width, height, cell int, fill, alt Color) []Color {
	if width <= 0 || height <= 0 {
		return nil
	}
	bounds := picture.Bounds()
	sourceWidth, sourceHeight := bounds.Dx(), bounds.Dy()
	out := make([]Color, width*height)
	for y := 0; y < height; y++ {
		y0 := y * sourceHeight / height
		y1 := max(y0+1, (y+1)*sourceHeight/height)
		for x := 0; x < width; x++ {
			x0 := x * sourceWidth / width
			x1 := max(x0+1, (x+1)*sourceWidth/width)
			var r, g, b, a, count uint64
			for sy := y0; sy < y1; sy++ {
				row := picture.Pix[picture.PixOffset(bounds.Min.X+x0, bounds.Min.Y+sy):]
				for sx := 0; sx < x1-x0; sx++ {
					pixel := row[sx*4 : sx*4+4]
					alpha := uint64(pixel[3])
					r += uint64(pixel[0]) * alpha
					g += uint64(pixel[1]) * alpha
					b += uint64(pixel[2]) * alpha
					a += alpha
					count++
				}
			}
			background := fill
			if (x/cell+y/cell)%2 == 1 {
				background = alt
			}
			out[y*width+x] = over(background, r, g, b, a, count)
		}
	}
	return out
}

// over composites the average of count pixels, whose color channels are
// summed premultiplied by their alpha (0 to 255 each) and whose alphas sum to
// a, over the background.
func over(background Color, r, g, b, a, count uint64) Color {
	if count == 0 || a == 0 {
		return background
	}
	br, bg, bb := background.channels()
	// The average pixel's coverage is a / (255 × count); its premultiplied
	// color is channel / (255 × count). Each result channel is
	// color + background × (1 − coverage), rounded.
	denominator := 255 * count
	mix := func(sum uint64, base uint8) uint8 {
		value := (sum + uint64(base)*(denominator-a) + denominator/2) / denominator
		return uint8(min(value, 255))
	}
	return RGB(mix(r, br), mix(g, bg), mix(b, bb))
}
