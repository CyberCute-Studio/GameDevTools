package imageresizer

import (
	"context"
	"image"
	"image/draw"
	"runtime/debug"
	"sync"

	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/decode"
	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/resize"
	"github.com/CyberCute-Studio/GameDevTools/internal/preset"
)

// previewMaxSide bounds each side of a preview, in pixels: twice the size the
// preview is shown at on a display at 100%, so it is scaled down, never up,
// at the usual display scales.
const previewMaxSide = 512

// previewReleaseThreshold is the decoded size of a source above which making
// its preview hands the memory back to the operating system once it is done,
// as decode.Inspect does for a content check, so selecting one large image
// after another does not keep several decoded at once (NFR-014).
const previewReleaseThreshold = 64 << 20

// releasePreviewMemory collects garbage and returns freed memory to the
// operating system; tests substitute it.
var releasePreviewMemory = debug.FreeOSMemory

// previewFunc makes the preview of the source at a path.
type previewFunc func(context.Context, string) (*image.NRGBA, error)

// makePreview decodes the source, upright (RSZ-018), and scales it to fit
// within previewMaxSide on each side, never enlarging it, with the resizer's
// own filter (RSZ-017), as an image with straight alpha. The decoded source
// is garbage once it returns, and a large one is handed back at once.
func makePreview(ctx context.Context, path string) (*image.NRGBA, error) {
	source, err := decode.Decode(ctx, path)
	if err != nil {
		return nil, err
	}
	release := source.DecodedBytes >= previewReleaseThreshold
	target := resize.Target{
		Width:  min(source.Width, previewMaxSide),
		Height: min(source.Height, previewMaxSide),
		Mode:   preset.ResizeFit,
	}
	resized, err := resize.Resize(ctx, source.Pixels, target)
	source = nil
	if release {
		defer releasePreviewMemory()
	}
	if err != nil {
		return nil, err
	}
	return straightAlpha(resized), nil
}

// straightAlpha returns the image as an *image.NRGBA whose bounds start at
// (0, 0), converting it unless it already is one.
func straightAlpha(picture image.Image) *image.NRGBA {
	if converted, ok := picture.(*image.NRGBA); ok && converted.Rect.Min == (image.Point{}) {
		return converted
	}
	bounds := picture.Bounds()
	converted := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(converted, converted.Rect, picture, bounds.Min, draw.Src)
	return converted
}

// previewResult is a finished preview of the item with ID id: its picture, or
// why it could not be made.
type previewResult struct {
	id      uint64
	picture *image.NRGBA
	err     error
}

// previewRequest asks for the preview of the item with ID id, whose source is
// at path.
type previewRequest struct {
	id   uint64
	path string
}

// previewer makes the selected image's preview (RSZ-051) on a goroutine of its
// own, off the GUI thread (TECH-005), one at a time, so making previews
// decodes at most one source at once (NFR-014). Only the latest request
// counts: a request cancels the preview being made, which stops at the next
// read of its source, and replaces any request still waiting, and a preview
// that was cancelled is not delivered. deliver is called on the worker's
// goroutine, which never touches the GUI. A preview held up by a read that
// blocks in the operating system, as on a network drive that stopped
// responding, holds up the next until the read returns.
type previewer struct {
	produce previewFunc
	deliver func(previewResult)

	mu sync.Mutex
	// next is the request waiting for the worker, or nil.
	next *previewRequest
	// cancel cancels the preview the worker is making, or is nil.
	cancel context.CancelFunc
	// wake has a value while the worker has a request to take; it is closed
	// once the previewer is.
	wake    chan struct{}
	started bool
	closed  bool
}

func newPreviewer(produce previewFunc, deliver func(previewResult)) *previewer {
	return &previewer{produce: produce, deliver: deliver, wake: make(chan struct{}, 1)}
}

// Request asks for the preview of the item with ID id, at path, cancelling
// the one being made and replacing any still waiting. The worker starts with
// the first request.
func (p *previewer) Request(id uint64, path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.next = &previewRequest{id: id, path: path}
	if !p.started {
		p.started = true
		go p.run()
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Cancel cancels the preview being made and drops any request waiting, as
// when the selection moves to an image without one.
func (p *previewer) Cancel() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		p.cancel()
	}
	p.next = nil
}

// Close cancels the preview being made and stops the worker once it returns;
// later requests are ignored. It does not wait: a preview only reads its
// source, so nothing is lost when the process exits around one.
func (p *previewer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.cancel != nil {
		p.cancel()
	}
	p.next = nil
	close(p.wake)
}

// run makes the requested previews, the latest one at a time, until the
// previewer is closed.
func (p *previewer) run() {
	for range p.wake {
		for {
			p.mu.Lock()
			request := p.next
			p.next = nil
			if request == nil || p.closed {
				p.mu.Unlock()
				break
			}
			ctx, cancel := context.WithCancel(context.Background())
			p.cancel = cancel
			p.mu.Unlock()
			picture, err := p.produce(ctx, request.path)
			p.mu.Lock()
			current := ctx.Err() == nil && !p.closed
			p.cancel = nil
			p.mu.Unlock()
			cancel()
			if current {
				p.deliver(previewResult{id: request.id, picture: picture, err: err})
			}
		}
	}
}
