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
		{input: "del\x7f", refusal: ui.OutputNameCharacters},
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

// TestMakePreviewFitsTheSource pins the preview's picture (RSZ-051): a large
// source is scaled down to fit within previewMaxSide, proportions kept, a
// small one keeps its size, its pixels come through, a source that cannot be
// decoded fails, and a large decode hands its memory back (NFR-014).
func TestMakePreviewFitsTheSource(t *testing.T) {
	directory := t.TempDir()
	released := 0
	release := releasePreviewMemory
	releasePreviewMemory = func() { released++ }
	t.Cleanup(func() { releasePreviewMemory = release })

	wide := writeFixture(t, directory, "wide.png", fixturePNG(t, fixtureFill(1000, 500, fixtureRed)))
	picture, err := makePreview(context.Background(), wide)
	if err != nil {
		t.Fatal(err)
	}
	if got := picture.Rect; got != image.Rect(0, 0, 512, 256) {
		t.Fatalf("1000 × 500 preview = %v, want 512 × 256", got)
	}
	if got := picture.NRGBAAt(256, 128); got != fixtureRed {
		t.Fatalf("preview pixel = %v, want %v", got, fixtureRed)
	}

	small := writeFixture(t, directory, "small.jpg", fixtureJPEG(t, fixtureFill(40, 20, fixtureBlue)))
	if picture, err = makePreview(context.Background(), small); err != nil || picture.Rect != image.Rect(0, 0, 40, 20) {
		t.Fatalf("40 × 20 preview = %v, %v", picture, err)
	}
	if released != 0 {
		t.Fatalf("small decodes released memory %d times", released)
	}

	large := writeFixture(t, directory, "large.png", fixturePNG(t, fixtureFill(4200, 4096, fixtureBlue)))
	if picture, err = makePreview(context.Background(), large); err != nil || picture.Rect != image.Rect(0, 0, 512, 499) {
		t.Fatalf("4200 × 4096 preview = %v, %v", picture.Rect, err)
	}
	if released != 1 {
		t.Fatalf("a large decode released memory %d times, want once", released)
	}

	if _, err := makePreview(context.Background(), filepath.Join(directory, "missing.png")); err == nil {
		t.Fatal("a missing source gave a preview")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := makePreview(ctx, wide); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled preview returned %v", err)
	}
}
