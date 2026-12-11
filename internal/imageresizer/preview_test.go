package imageresizer

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/output"
	"github.com/CyberCute-Studio/GameDevTools/internal/ui"
)

// TestParseOutputName pins how the Output file name field's text becomes an
// output name (RSZ-031): spaces around it and a typed image extension are
// dropped, nothing left means the source's own name, and a name no file may
// have is refused with the message the field shows (UX-003).
func TestParseOutputName(t *testing.T) {
	longest := strings.Repeat("a", output.MaxNameLength)
	tooLong := fmt.Sprintf(ui.OutputNameTooLong, output.MaxNameLength)
	for _, test := range []struct {
		input, want, refusal string
	}{
		{input: "", want: ""},
		{input: "   ", want: ""},
		{input: ".png", want: ""},
		{input: "hero", want: "hero"},
		{input: "  hero  ", want: "hero"},
		{input: "hero.png", want: "hero"},
		{input: "hero.JPEG ", want: "hero"},
		{input: "hero .jpg", want: "hero"},
		{input: "hero.png.png", want: "hero.png"},
		{input: "map.tiles", want: "map.tiles"},
		{input: "hero.gif", want: "hero.gif"},
		{input: "Ünïcode 精灵", want: "Ünïcode 精灵"},
		{input: longest, want: longest},
		{input: longest + ".png", want: longest},
		{input: longest + "a", refusal: tooLong},
		// Each character in a UTF-16 surrogate pair counts as two.
		{input: strings.Repeat("😀", output.MaxNameLength/2+1), refusal: tooLong},
		{input: "a/b", refusal: ui.OutputNameCharacters},
		{input: `a\b`, refusal: ui.OutputNameCharacters},
		{input: "C:hero", refusal: ui.OutputNameCharacters},
		{input: "what?", refusal: ui.OutputNameCharacters},
		{input: "all*", refusal: ui.OutputNameCharacters},
		{input: `"quoted"`, refusal: ui.OutputNameCharacters},
		{input: "<tag>", refusal: ui.OutputNameCharacters},
		{input: "a|b", refusal: ui.OutputNameCharacters},
		{input: "tab\there", refusal: ui.OutputNameCharacters},
		// Windows takes DEL in a file name, as it does every character but
		// those below 0x20 and the nine it forbids.
		{input: "del\x7f", want: "del\x7f"},
	} {
		got, err := ParseOutputName(test.input)
		switch {
		case test.refusal != "":
			if err == nil || err.Error() != test.refusal {
				t.Errorf("ParseOutputName(%q) = %q, %v; want the refusal %q", test.input, got, err, test.refusal)
			}
		case err != nil || got != test.want:
			t.Errorf("ParseOutputName(%q) = %q, %v; want %q", test.input, got, err, test.want)
		}
	}
}

// TestPreviewerDeliversOnlyTheLatestRequest pins the previewer's one-at-a-time
// worker (RSZ-051, NFR-014): a request cancels the preview being made, which
// is then not delivered, a request replaced while it waited is never made,
// Cancel drops what was asked for, and nothing is made once it is closed.
func TestPreviewerDeliversOnlyTheLatestRequest(t *testing.T) {
	started := make(chan string, 8)
	releaseFirst := make(chan struct{})
	produce := func(ctx context.Context, path string) (*image.NRGBA, error) {
		started <- path
		switch path {
		case "first":
			// It stops only once cancelled and released, so the requests
			// made meanwhile wait.
			<-ctx.Done()
			<-releaseFirst
			return nil, ctx.Err()
		case "held":
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return image.NewNRGBA(image.Rect(0, 0, 1, 1)), nil
	}
	delivered := make(chan previewResult, 8)
	previews := newPreviewer(produce, func(result previewResult) { delivered <- result })
	defer previews.Close()
	wait := func(want string) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("made the preview of %q, want %q", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the preview of %q was not made", want)
		}
	}

	previews.Request(1, "first")
	wait("first")
	previews.Request(2, "replaced")
	previews.Request(3, "latest")
	// The cancelled preview has not stopped, well within the previewer's
	// patience, so the latest waits for it.
	select {
	case path := <-started:
		t.Fatalf("made the preview of %q before the cancelled one stopped", path)
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseFirst)
	wait("latest")
	select {
	case result := <-delivered:
		if result.id != 3 || result.err != nil || result.picture == nil {
			t.Fatalf("delivered %+v, want the latest preview", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the latest preview was not delivered")
	}

	previews.Request(4, "held")
	wait("held")
	previews.Cancel()
	previews.Close()
	previews.Request(5, "after")
	select {
	case result := <-delivered:
		t.Fatalf("delivered %+v after it was cancelled", result)
	case path := <-started:
		t.Fatalf("made the preview of %q after the previewer was closed", path)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestPreviewerSetsAsideAPreviewThatDoesNotStop pins that a preview whose read
// blocks in the operating system, which never observes its cancellation,
// holds up the next one only for the previewer's patience: its worker is then
// set aside, the requested preview is made and delivered, and the one set
// aside delivers nothing once it returns.
func TestPreviewerSetsAsideAPreviewThatDoesNotStop(t *testing.T) {
	started := make(chan string, 8)
	unblock := make(chan struct{})
	returned := make(chan struct{})
	produce := func(ctx context.Context, path string) (*image.NRGBA, error) {
		started <- path
		if path == "blocked" {
			// A read blocked in the operating system ignores its context.
			defer close(returned)
			<-unblock
		}
		return image.NewNRGBA(image.Rect(0, 0, 1, 1)), nil
	}
	delivered := make(chan previewResult, 8)
	previews := newPreviewer(produce, func(result previewResult) { delivered <- result })
	previews.patience = 50 * time.Millisecond
	defer previews.Close()
	wait := func(want string) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("made the preview of %q, want %q", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the preview of %q was not made", want)
		}
	}

	previews.Request(1, "blocked")
	wait("blocked")
	previews.Request(2, "local")
	wait("local")
	select {
	case result := <-delivered:
		if result.id != 2 || result.err != nil || result.picture == nil {
			t.Fatalf("delivered %+v, want the preview of the local image", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the preview requested after the blocked one was not delivered")
	}

	// A worker serves later requests while the one set aside is still
	// blocked.
	previews.Request(3, "later")
	wait("later")
	select {
	case result := <-delivered:
		if result.id != 3 {
			t.Fatalf("delivered %+v, want the later preview", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the later preview was not delivered")
	}
	close(unblock)
	<-returned
	select {
	case result := <-delivered:
		t.Fatalf("the preview set aside delivered %+v", result)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestPreviewerStoppedFollowsThePreviewBeingMade pins what a resize job waits
// on as it starts (NFR-014): Stopped is closed while no preview is being made,
// stays open while one is, cancelled or not, and is closed once the cancelled
// preview returns, or once its worker is set aside when it does not.
func TestPreviewerStoppedFollowsThePreviewBeingMade(t *testing.T) {
	started := make(chan string, 8)
	release := map[string]chan struct{}{"slow": make(chan struct{}), "blocked": make(chan struct{})}
	produce := func(ctx context.Context, path string) (*image.NRGBA, error) {
		started <- path
		// Neither observes its cancellation, as a decode past its last read
		// and a read blocked in the operating system do not.
		<-release[path]
		return nil, errors.New("stopped")
	}
	previews := newPreviewer(produce, func(previewResult) {})
	// The slow preview stops well within the previewer's patience.
	previews.patience = time.Minute
	defer previews.Close()
	closed := func(stopped <-chan struct{}) bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}
	if !closed(previews.Stopped()) {
		t.Fatal("Stopped is open while no preview was ever made")
	}

	previews.Request(1, "slow")
	if got := <-started; got != "slow" {
		t.Fatalf("made the preview of %q, want slow", got)
	}
	stopped := previews.Stopped()
	if closed(stopped) {
		t.Fatal("Stopped is closed while a preview is being made")
	}
	previews.Cancel()
	if closed(stopped) || closed(previews.Stopped()) {
		t.Fatal("Stopped is closed as the preview is cancelled, before it stops")
	}
	close(release["slow"])
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stopped stayed open once the cancelled preview returned")
	}

	previews.Request(2, "blocked")
	if got := <-started; got != "blocked" {
		t.Fatalf("made the preview of %q, want blocked", got)
	}
	stopped = previews.Stopped()
	previews.patience = 50 * time.Millisecond
	previews.Cancel()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Stopped stayed open once the preview that did not stop was set aside")
	}
	if !closed(previews.Stopped()) {
		t.Fatal("Stopped is open once the preview being made was set aside")
	}
	close(release["blocked"])
}

// TestMakePreviewFitsTheSource pins the preview's picture (RSZ-051): a large
// source is scaled down to fit within previewMaxSide, proportions kept, a
// small one keeps its size, its pixels come through, a source that cannot be
// decoded fails, and making a preview that allocated a large amount hands it
// back, whether it succeeded or failed part-way, as a cancelled one does
// (NFR-014).
func TestMakePreviewFitsTheSource(t *testing.T) {
	directory := t.TempDir()
	released := 0
	release := releasePreviewMemory
	releasePreviewMemory = func() { released++ }
	t.Cleanup(func() { releasePreviewMemory = release })
	bounds := func(picture *image.NRGBA) any {
		if picture == nil {
			return "no picture"
		}
		return picture.Rect
	}
	fits := func(picture *image.NRGBA, err error, want image.Rectangle) bool {
		return err == nil && picture != nil && picture.Rect == want
	}

	wide := writeFixture(t, directory, "wide.png", fixturePNG(t, fixtureFill(1000, 500, fixtureRed)))
	picture, err := makePreview(context.Background(), wide)
	if !fits(picture, err, image.Rect(0, 0, 512, 256)) {
		t.Fatalf("1000 × 500 preview = %v, %v; want 512 × 256", bounds(picture), err)
	}
	if got := picture.NRGBAAt(256, 128); got != fixtureRed {
		t.Fatalf("preview pixel = %v, want %v", got, fixtureRed)
	}

	small := writeFixture(t, directory, "small.jpg", fixtureJPEG(t, fixtureFill(40, 20, fixtureBlue)))
	if picture, err = makePreview(context.Background(), small); !fits(picture, err, image.Rect(0, 0, 40, 20)) {
		t.Fatalf("40 × 20 preview = %v, %v", bounds(picture), err)
	}
	if released != 0 {
		t.Fatalf("small decodes released memory %d times", released)
	}

	content := fixturePNG(t, fixtureFill(4200, 4096, fixtureBlue))
	large := writeFixture(t, directory, "large.png", content)
	if picture, err = makePreview(context.Background(), large); !fits(picture, err, image.Rect(0, 0, 512, 499)) {
		t.Fatalf("4200 × 4096 preview = %v, %v", bounds(picture), err)
	}
	if released != 1 {
		t.Fatalf("a large decode released memory %d times, want once", released)
	}
	// Cut short, the source fails once its pixels are allocated, as one
	// cancelled part-way does.
	cut := writeFixture(t, directory, "cut.png", content[:len(content)/2])
	if picture, err = makePreview(context.Background(), cut); err == nil {
		t.Fatalf("a source cut short gave a preview %v", bounds(picture))
	}
	if released != 2 {
		t.Fatalf("a large decode that failed part-way released memory %d times in all, want twice", released)
	}

	if _, err := makePreview(context.Background(), filepath.Join(directory, "missing.png")); err == nil {
		t.Fatal("a missing source gave a preview")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := makePreview(ctx, wide); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled preview returned %v", err)
	}
	if released != 2 {
		t.Fatalf("previews that allocated little released memory, %d releases in all", released)
	}
}
