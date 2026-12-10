//go:build windows

package ui

import (
	"image"
	"image/color"
	"testing"
	"unsafe"
)

// TestControlsClipTheirSiblings pins that every control the package creates
// clips its drawing to the siblings above it, so the content scrolling
// beneath the main window's pinned primary action never draws over it
// (APP-009).
func TestControlsClipTheirSiblings(t *testing.T) {
	parent := newTestParent(t)
	label, err := NewLabel(parent, "Source images")
	if err != nil {
		t.Fatal(err)
	}
	button, err := NewButton(parent, "Start Resize", ButtonOptions{ID: 30})
	if err != nil {
		t.Fatal(err)
	}
	list, err := NewListBox(parent, 31)
	if err != nil {
		t.Fatal(err)
	}
	panel, err := NewPanel(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, control := range []Control{label.Control, button.Control, list.Control, panel.Control} {
		style, _, _ := procGetWindowLongPtrW.Call(uintptr(control.Handle()), gwlStyle)
		if style&wsClipSiblings == 0 {
			t.Errorf("%q does not clip its siblings", control.Text())
		}
	}
}

// TestPanelTakesThePointerAndDrawsItsSurface pins that a panel answers a hit
// test itself, rather than letting the pointer through to the control it
// covers as a static control does, and is drawn in the surface behind it
// with a divider along its bottom edge.
func TestPanelTakesThePointerAndDrawsItsSurface(t *testing.T) {
	withPalette(t, false)
	parent := newTestParent(t)
	panel, err := NewPanel(parent)
	if err != nil {
		t.Fatal(err)
	}
	panel.Move(0, 0, 120, 40)
	if hit, _, _ := procSendMessageW.Call(uintptr(panel.Handle()), wmNCHitTest, 0, 0); hit != htClient {
		t.Fatalf("hit test = %d, want HTCLIENT", hit)
	}
	p := CurrentPalette()
	buffer := drawInto(t, 120, 40, func(dc uintptr) {
		drawPanel(&themeDrawItem{ctlType: odtStatic, hwndItem: uintptr(panel.Handle()), hdc: dc, rcItem: themeRect{Right: 120, Bottom: 40}})
	})
	if got := buffer.at(60, 10); got != p.Window {
		t.Errorf("panel surface = %06x, want %06x", got, p.Window)
	}
	if got := buffer.at(60, 39); got != p.Divider {
		t.Errorf("panel divider = %06x, want %06x", got, p.Divider)
	}
	item := themeDrawItem{ctlType: odtStatic, hwndItem: uintptr(panel.Handle()), hdc: buffer.dc, rcItem: themeRect{Right: 120, Bottom: 40}}
	if result, handled := ThemeMessage(parent, wmDrawItem, 0, uintptr(unsafe.Pointer(&item))); !handled || result != 1 {
		t.Fatalf("ThemeMessage(WM_DRAWITEM) for a panel = %d, %v", result, handled)
	}
}

// TestImageViewShowsAPictureOrAMessage pins the image view behind the
// selected image's preview (RSZ-051): its text, which a screen reader reads,
// is the picture's description or the message, the picture is fitted
// inside the frame without enlarging it and centered, and a message is shown
// in place of a picture.
func TestImageViewShowsAPictureOrAMessage(t *testing.T) {
	withPalette(t, false)
	parent := newTestParent(t)
	view, err := NewImageView(parent, "No image selected")
	if err != nil {
		t.Fatal(err)
	}
	view.Move(0, 0, 100, 60)
	if view.Text() != "No image selected" || view.Message() != "No image selected" || view.Picture() != nil {
		t.Fatalf("new view: text %q, message %q, picture %v", view.Text(), view.Message(), view.Picture())
	}
	picture := image.NewNRGBA(image.Rect(0, 0, 20, 10))
	for i := range picture.Pix {
		picture.Pix[i] = 0xff
	}
	for y := range 10 {
		for x := range 10 {
			picture.SetNRGBA(x, y, color.NRGBA{R: 0xff, A: 0xff})
		}
	}
	view.SetPicture(picture, "Preview of a.png")
	if view.Text() != "Preview of a.png" || view.Message() != "" || view.Picture() != picture {
		t.Fatalf("picture: text %q, message %q", view.Text(), view.Message())
	}
	buffer := drawInto(t, 100, 60, func(dc uintptr) {
		drawImageView(&themeDrawItem{ctlType: odtStatic, hwndItem: uintptr(view.Handle()), hdc: dc, rcItem: themeRect{Right: 100, Bottom: 60}})
	})
	// The 20 × 10 picture fits the 88 × 48 inside the frame as it is, so it
	// is drawn at its size, centered: its left half red, its right half white.
	if got := buffer.at(50-5, 30); got != RGB(0xff, 0, 0) {
		t.Errorf("picture's left half = %06x, want red", got)
	}
	if got := buffer.at(50+5, 30); got != RGB(0xff, 0xff, 0xff) {
		t.Errorf("picture's right half = %06x, want white", got)
	}
	if got := buffer.at(20, 30); got == RGB(0xff, 0, 0) || got == RGB(0xff, 0xff, 0xff) {
		t.Errorf("the picture was enlarged: %06x outside it", got)
	}
	view.SetMessage("No preview available")
	if view.Text() != "No preview available" || view.Picture() != nil {
		t.Fatalf("message: text %q, picture %v", view.Text(), view.Picture())
	}
	procDestroyWindow.Call(uintptr(view.Handle()))
	themeMutex.Lock()
	_, kept := imageViews[view.Handle()]
	themeMutex.Unlock()
	if kept {
		t.Fatal("a destroyed image view's state was kept")
	}
}

// TestPanelsAndImageViewsRedrawWholeAsTheyResize pins that a panel and an
// image view are drawn whole again as their size changes, larger or smaller:
// the static class would redraw only the part a larger one gains, leaving its
// old divider or frame edge inside it, and nothing of a smaller one.
func TestPanelsAndImageViewsRedrawWholeAsTheyResize(t *testing.T) {
	const rdwUpdateNow = 0x0100
	withPalette(t, false)
	parent := newTestParent(t)
	routeThroughTheme(t, parent)
	// Windows keeps no repaint pending for a window that is not shown.
	procShowWindowTest.Call(uintptr(parent), swShowNoActivate)
	panel, err := NewPanel(parent)
	if err != nil {
		t.Fatal(err)
	}
	view, err := NewImageView(parent, "No image selected")
	if err != nil {
		t.Fatal(err)
	}
	// Whatever is still to be drawn is drawn as the test ends, so no repaint
	// stays pending for the shown window.
	t.Cleanup(func() { procThemeRedrawWindow.Call(uintptr(parent), 0, 0, rdwUpdateNow|rdwAllChildren) })
	for _, control := range []struct {
		name string
		Control
		y int32
	}{{"panel", panel.Control, 0}, {"image view", view.Control, 120}} {
		control.Move(0, control.y, 100, 60)
		for _, size := range [][2]int32{{200, 60}, {150, 40}} {
			procThemeRedrawWindow.Call(uintptr(parent), 0, 0, rdwUpdateNow|rdwAllChildren)
			control.Move(0, control.y, size[0], size[1])
			var pending themeRect
			procTestGetUpdateRect.Call(uintptr(control.Handle()), uintptr(unsafe.Pointer(&pending)), 0)
			if want := (themeRect{Right: size[0], Bottom: size[1]}); pending != want {
				t.Errorf("%s resized to %d × %d: %+v is to be drawn again, want all of it", control.name, size[0], size[1], pending)
			}
		}
	}
}

// TestFitInsideNeverEnlarges pins the size a picture is shown at: as it is
// when it fits, otherwise scaled down uniformly to the box's binding side,
// rounded, and at least one pixel.
func TestFitInsideNeverEnlarges(t *testing.T) {
	for _, test := range []struct {
		width, height, boxWidth, boxHeight int
		wantWidth, wantHeight              int
	}{
		{20, 10, 100, 60, 20, 10},
		{100, 60, 100, 60, 100, 60},
		{1000, 500, 200, 140, 200, 100},
		{500, 1000, 200, 140, 70, 140},
		{10000, 1, 200, 140, 200, 1},
		{0, 10, 200, 140, 0, 0},
		{10, 10, 0, 140, 0, 0},
	} {
		width, height := fitInside(test.width, test.height, test.boxWidth, test.boxHeight)
		if width != test.wantWidth || height != test.wantHeight {
			t.Errorf("fitInside(%d × %d in %d × %d) = %d × %d, want %d × %d", test.width, test.height, test.boxWidth, test.boxHeight, width, height, test.wantWidth, test.wantHeight)
		}
	}
}

// TestScalePictureAveragesOverACheckerboard pins how a picture is scaled
// down: each shown pixel averages the source pixels it covers, weighted by
// their alpha, and is composited over the checkerboard, which a transparent
// pixel shows as it is.
func TestScalePictureAveragesOverACheckerboard(t *testing.T) {
	fill, alt := RGB(0x10, 0x10, 0x10), RGB(0x30, 0x30, 0x30)
	picture := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	// The left 2 × 2 is half red, half transparent; the right is clear.
	picture.SetNRGBA(0, 0, color.NRGBA{R: 0xff, A: 0xff})
	picture.SetNRGBA(1, 0, color.NRGBA{R: 0xff, A: 0xff})
	scaled := scalePicture(picture, 2, 1, 1, fill, alt)
	// Half covered by red: 0xff/2 + 0x10/2, rounded.
	if want := RGB(0x88, 0x08, 0x08); scaled[0] != want {
		t.Errorf("half-covered pixel = %06x, want %06x", scaled[0], want)
	}
	if scaled[1] != alt {
		t.Errorf("transparent pixel = %06x, want the checkerboard's %06x", scaled[1], alt)
	}
	if got := scalePicture(picture, 0, 1, 1, fill, alt); got != nil {
		t.Errorf("scaling to nothing gave %d pixels", len(got))
	}
}

// drawnBuffer is a bitmap a test draws into and reads back.
type drawnBuffer struct {
	*paintBuffer
}

func (b drawnBuffer) at(x, y int) Color {
	return b.canvas.pixels[y*b.canvas.width+x] & 0xffffff
}

// drawInto draws into a width × height bitmap compatible with the screen and
// returns it, released once the test ends.
func drawInto(t *testing.T, width, height int32, draw func(dc uintptr)) drawnBuffer {
	t.Helper()
	screen, _, _ := procThemeGetDC.Call(0)
	t.Cleanup(func() { procThemeReleaseDC.Call(0, screen) })
	target, ok := newPaintBuffer(screen, width, height)
	if !ok {
		t.Fatal("the target bitmap could not be created")
	}
	t.Cleanup(target.release)
	draw(target.dc)
	return drawnBuffer{target}
}
