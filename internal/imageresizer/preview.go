package imageresizer

import (
	"context"
	"image"
	"image/draw"
	"runtime/debug"
	"sync"
	"time"

	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/decode"
	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/resize"
	"github.com/CyberCute-Studio/GameDevTools/internal/preset"
)

// previewMaxSide bounds each side of a preview, in pixels: twice the size the
// preview is shown at on a display at 100%, so it is scaled down, never up,
// at the usual display scales.
const previewMaxSide = 512

// previewReleaseThreshold is the memory making a preview must have allocated
// for it to hand that memory back to the operating system before it returns,
// as decode.Inspect does for a content check, so selecting one large image
// after another does not keep several decoded at once (NFR-014).
const previewReleaseThreshold = 64 << 20

// releasePreviewMemory collects garbage and returns freed memory to the
// operating system; tests substitute it.
var releasePreviewMemory = debug.FreeOSMemory

// previewPatience is how long a preview a request cancelled may take to stop
// before the previewer sets its worker aside and makes the requested one
// without it. A cancelled preview stops at the next read of its source,
// within moments, or once the part of its decode that reads nothing more is
// done, within a few seconds for the largest sources; one whose read blocks
// in the operating system, as on a network drive that stopped responding,
// may not stop for minutes.
const previewPatience = 5 * time.Second

// previewFunc makes the preview of the source at a path.
type previewFunc func(context.Context, string) (*image.NRGBA, error)

// makePreview decodes the source, upright (RSZ-018), and scales it to fit
// within previewMaxSide on each side, never enlarging it, with the resizer's
// own filter (RSZ-017), as an image with straight alpha. The decoded source
// is garbage once it returns, and when making the preview allocated a large
// amount — whether it then succeeded, failed, or was cancelled part-way, as
// when another image is selected — that memory is handed back at once.
func makePreview(ctx context.Context, path string) (*image.NRGBA, error) {
	before := decode.HeapAllocated()
	picture, err := fitPreview(ctx, path)
	if decode.HeapAllocated()-before >= previewReleaseThreshold {
		releasePreviewMemory()
	}
	return picture, err
}

// fitPreview makes the preview makePreview returns, which then hands back
// what it allocated: the decoded source is garbage once fitPreview returns.
func fitPreview(ctx context.Context, path string) (*image.NRGBA, error) {
	source, err := decode.Decode(ctx, path)
	if err != nil {
		return nil, err
	}
	target := resize.Target{
		Width:  min(source.Width, previewMaxSide),
		Height: min(source.Height, previewMaxSide),
		Mode:   preset.ResizeFit,
	}
	resized, err := resize.Resize(ctx, source.Pixels, target)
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
// goroutine, which never touches the GUI.
//
// A read blocked in the operating system, as on a network drive that stopped
// responding, never returns to observe a cancellation, so a cancelled preview
// that has not stopped within patience has its worker set aside, as the
// content checks' inspector sets aside a blocked check's: a new worker makes
// the next preview, and the one set aside exits, delivering nothing, once
// its read returns. Until then it keeps what its preview had allocated while
// the next is made: for as long as the read blocks when it stopped part-way,
// and nothing when it blocked before the decoder allocated the pixels, as a
// preview started on a drive that had already stopped responding does.
type previewer struct {
	produce  previewFunc
	deliver  func(previewResult)
	patience time.Duration

	mu sync.Mutex
	// next is the request waiting for the worker, or nil.
	next *previewRequest
	// serving numbers the worker that makes the requested previews, or is 0
	// while none runs; workers counts the workers started.
	serving, workers uint64
	// cancel cancels the preview the serving worker is making, or is nil
	// while it makes none; making numbers that preview among those started,
	// counted by made, and stopping is set once it is cancelled. stopped is
	// closed once that preview returns or its worker is set aside, and is nil
	// while none is being made (Stopped).
	cancel       context.CancelFunc
	making, made uint64
	stopping     bool
	stopped      chan struct{}
	closed       bool
}

// noPreview is the channel Stopped returns while no preview is being made.
var noPreview = func() chan struct{} {
	idle := make(chan struct{})
	close(idle)
	return idle
}()

func newPreviewer(produce previewFunc, deliver func(previewResult)) *previewer {
	return &previewer{produce: produce, deliver: deliver, patience: previewPatience}
}

// Request asks for the preview of the item with ID id, at path, cancelling
// the one being made and replacing any still waiting. A worker starts when
// none runs.
func (p *previewer) Request(id uint64, path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.next = &previewRequest{id: id, path: path}
	if p.serving == 0 {
		p.startLocked()
		return
	}
	p.stopLocked()
}

// Cancel cancels the preview being made and drops any request waiting, as
// when the selection moves to an image without one.
func (p *previewer) Cancel() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next = nil
	p.stopLocked()
}

// Stopped returns a channel that is closed once no preview is being made: at
// once while none is, or once the one being made returns or, cancelled, has
// its worker set aside, within patience. A resize job cancels the preview
// being made as it starts and waits on this, off the GUI thread, before it
// decodes anything, so the preview does not decode beside the job's own
// images, whose memory budget leaves no room for it (NFR-014). A worker set
// aside keeps what its preview had allocated, as previewer describes.
func (p *previewer) Stopped() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped == nil {
		return noPreview
	}
	return p.stopped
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
	p.next = nil
	if p.cancel != nil {
		p.cancel()
	}
}

// startLocked starts a worker to make the requested previews. The caller
// holds mu.
func (p *previewer) startLocked() {
	p.workers++
	p.serving = p.workers
	go p.run(p.serving)
}

// stopLocked cancels the preview being made, unless it already is, and sets
// its worker aside if it has not stopped within patience (setAside). The
// caller holds mu.
func (p *previewer) stopLocked() {
	if p.cancel == nil || p.stopping {
		return
	}
	p.cancel()
	p.stopping = true
	worker, making := p.serving, p.making
	time.AfterFunc(p.patience, func() { p.setAside(worker, making) })
}

// setAside sets the worker aside if it is still making the preview numbered
// making, which was cancelled, and starts a new worker for a request waiting
// behind it.
func (p *previewer) setAside(worker, making uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.serving != worker || p.making != making {
		return
	}
	close(p.stopped)
	p.serving, p.making, p.cancel, p.stopping, p.stopped = 0, 0, nil, false, nil
	if p.next != nil {
		p.startLocked()
	}
}

// run makes the requested previews, the latest one at a time, until none is
// waiting, the previewer is closed, or the worker is set aside.
func (p *previewer) run(worker uint64) {
	for {
		p.mu.Lock()
		if p.serving != worker {
			// Set aside while its preview was being made: a new worker makes
			// the requested previews now, or will once one is requested.
			p.mu.Unlock()
			return
		}
		request := p.next
		p.next = nil
		if request == nil || p.closed {
			p.serving = 0
			p.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		p.made++
		p.making, p.cancel, p.stopping, p.stopped = p.made, cancel, false, make(chan struct{})
		p.mu.Unlock()
		picture, err := p.produce(ctx, request.path)
		p.mu.Lock()
		current := ctx.Err() == nil && !p.closed
		if p.serving == worker {
			close(p.stopped)
			p.making, p.cancel, p.stopping, p.stopped = 0, nil, false, nil
		}
		p.mu.Unlock()
		cancel()
		if current {
			p.deliver(previewResult{id: request.id, picture: picture, err: err})
		}
	}
}
