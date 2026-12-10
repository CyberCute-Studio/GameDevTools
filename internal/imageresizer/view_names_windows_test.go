//go:build windows

package imageresizer

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/job"
	"github.com/CyberCute-Studio/GameDevTools/internal/ui"
)

// typeOutputName types text into the Output file name field and moves the
// focus off it, which commits it.
func typeOutputName(view *NativeView, text string) {
	view.outputName.Edit.SetText(text)
	view.NativeCommand(sourcesCommandBase+outputNameCommand, ui.NotificationEditKillFocus)
}

// TestNativeViewNamesTheSelectedImagesOutput pins the Output file name field
// (RSZ-031): it edits the one selected image's name, which its row shows, and
// is disabled for none or several; it drops a typed extension, refuses a name
// no file may have beside the field while the image keeps its name, says so
// when the selection moves on with refused text, and clears the name back to
// the source's own.
func TestNativeViewNamesTheSelectedImagesOutput(t *testing.T) {
	view, dispatcher := newSourcesTestView(t)
	directory := sourceDir(t, view)
	view.NativeDropFiles([]string{writeViewSource(t, directory, "a.png"), writeViewSource(t, directory, "b.png")})
	settle(t, view, dispatcher)
	if enabled(view.outputName.Edit) {
		t.Fatal("the field is enabled with no image selected")
	}

	selectRow(view, 0)
	if !enabled(view.outputName.Edit) || view.outputName.Edit.Text() != "" {
		t.Fatalf("selected image: enabled %v, text %q", enabled(view.outputName.Edit), view.outputName.Edit.Text())
	}
	typeOutputName(view, "  hero.PNG ")
	if got := view.inventory.Item(0).OutputName; got != "hero" {
		t.Fatalf("output name = %q, want hero", got)
	}
	if got := view.outputName.Edit.Text(); got != "hero" {
		t.Fatalf("field after commit = %q, want the name as it is kept", got)
	}
	if got := view.list.ItemText(0); !strings.HasPrefix(got, "a.png → hero — ") {
		t.Fatalf("row = %q", got)
	}
	if got := view.status.Text(); got != "Success: "+"a.png will be saved as hero, with the output format's extension." {
		t.Fatalf("status = %q", got)
	}

	typeOutputName(view, "a/b")
	if got := view.outputName.Error.Text(); got != ui.FormatError(ui.ErrorValidation, errors.New(ui.OutputNameCharacters)) {
		t.Fatalf("refusal = %q", got)
	}
	if got := view.inventory.Item(0).OutputName; got != "hero" {
		t.Fatalf("a refused name replaced %q with %q", "hero", got)
	}
	selectRow(view, 1)
	if got := view.status.Text(); !strings.Contains(got, "The output file name typed for a.png was not kept") {
		t.Fatalf("status after moving on from a refused name = %q", got)
	}
	if view.outputName.Edit.Text() != "" || view.outputName.Error.Text() != "" {
		t.Fatalf("field for b.png: text %q, message %q", view.outputName.Edit.Text(), view.outputName.Error.Text())
	}

	// Text typed and not yet committed goes with the image as the selection
	// moves on.
	view.outputName.Edit.SetText("villain")
	selectRow(view, 0)
	if got := view.inventory.Item(1).OutputName; got != "villain" {
		t.Fatalf("b.png's name = %q, want the text typed before the selection moved", got)
	}
	if got := view.outputName.Edit.Text(); got != "hero" {
		t.Fatalf("field for a.png = %q, want hero", got)
	}

	for row := 0; row < view.list.Count(); row++ {
		view.list.SetSelected(row, true)
	}
	view.refreshSourceSelection()
	if enabled(view.outputName.Edit) || view.outputName.Edit.Text() != "" {
		t.Fatal("the field edits an image while several are selected")
	}

	selectRow(view, 0)
	typeOutputName(view, ".jpg")
	if got := view.inventory.Item(0).OutputName; got != "" {
		t.Fatalf("output name = %q, want the source's own", got)
	}
	if got := view.list.ItemText(0); !strings.HasPrefix(got, "a.png — ") {
		t.Fatalf("row after clearing the name = %q", got)
	}
	if got := view.status.Text(); got != "Success: a.png will be saved under its own name." {
		t.Fatalf("status after clearing the name = %q", got)
	}
}

// TestNativeViewStartResizeTakesTheTypedOutputName pins that Start Resize
// commits the Output file name field's text first (RSZ-031): a name the field
// refuses starts no job and is explained beside the job's progress, and one it
// accepts goes into the job, whose input carries it.
func TestNativeViewStartResizeTakesTheTypedOutputName(t *testing.T) {
	view, dispatcher := newSourcesTestView(t)
	directory := sourceDir(t, view)
	view.NativeDropFiles([]string{writeViewSource(t, directory, "a.png")})
	settle(t, view, dispatcher)
	var requests []job.Request
	view.run = func(ctx context.Context, request job.Request, observe func(job.Event)) (job.Summary, error) {
		requests = append(requests, request)
		return job.Summary{Items: make([]job.Status, len(request.Inputs))}, nil
	}
	selectRow(view, 0)

	view.outputName.Edit.SetText("what?")
	view.NativeAction()
	if view.active != nil || len(requests) != 0 {
		t.Fatal("a job started with a refused output name")
	}
	if got := view.jobStatus.Text(); !strings.Contains(got, ui.OutputNameCharacters) {
		t.Fatalf("job status = %q", got)
	}
	if got := view.outputName.Error.Text(); !strings.Contains(got, ui.OutputNameCharacters) {
		t.Fatalf("field message = %q", got)
	}

	view.outputName.Edit.SetText("later")
	view.NativeAction()
	drainJob(t, view, dispatcher)
	waitJobDone(t, view)
	if len(requests) != 1 || requests[0].Inputs[0].Name != "later" {
		t.Fatalf("job inputs = %+v, want the name typed", requests)
	}
}

// previewDelivery holds the previews the view's previewer delivers, so a test
// can apply them on the GUI thread.
type previewDelivery struct {
	results chan previewResult
}

// usePreviews gives the view a previewer that makes previews with produce and
// hands them to the test rather than to the dispatcher.
func usePreviews(view *NativeView, produce previewFunc) *previewDelivery {
	delivery := &previewDelivery{results: make(chan previewResult, 16)}
	view.previews.Close()
	view.previews = newPreviewer(produce, func(result previewResult) { delivery.results <- result })
	return delivery
}

// next returns the next preview delivered.
func (d *previewDelivery) next(t *testing.T) previewResult {
	t.Helper()
	select {
	case result := <-d.results:
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("no preview was delivered")
	}
	return previewResult{}
}

// TestNativeViewPreviewsTheSelectedImage pins the preview beside the source
// list (RSZ-051): it says no image is selected, shows a Ready image's preview
// once it arrives, named for the image, is not made again while the same image
// stays selected, ignores a preview that arrives for an image no longer
// selected, and says there is none for an image that cannot be resized.
func TestNativeViewPreviewsTheSelectedImage(t *testing.T) {
	view, dispatcher := newSourcesTestView(t)
	directory := sourceDir(t, view)
	made := make(chan string, 16)
	delivery := usePreviews(view, func(ctx context.Context, path string) (*image.NRGBA, error) {
		made <- path
		return makePreview(ctx, path)
	})
	first := writeViewSource(t, directory, "a.png")
	view.NativeDropFiles([]string{first, writeViewSource(t, directory, "b.png"), writeViewSource(t, directory, "notes.bmp")})
	settle(t, view, dispatcher)
	if got := view.preview.Message(); got != ui.PreviewNoSelection {
		t.Fatalf("preview without a selection = %q", got)
	}

	selectRow(view, 0)
	if got := view.preview.Message(); got != ui.PreviewLoading {
		t.Fatalf("preview while it is made = %q", got)
	}
	result := delivery.next(t)
	view.applyPreview(result)
	if picture := view.preview.Picture(); picture == nil || picture.Rect.Dx() != 4 || picture.Rect.Dy() != 3 {
		t.Fatalf("preview picture = %v", picture)
	}
	if got := view.preview.Text(); got != "Preview of a.png" {
		t.Fatalf("preview text = %q", got)
	}
	if got := <-made; got != first {
		t.Fatalf("preview made of %q, want %q", got, first)
	}
	view.refreshSourceSelection()
	if len(made) != 0 {
		t.Fatal("the preview was made again for the same image")
	}

	selectRow(view, 1)
	stale := result
	view.applyPreview(stale)
	if got := view.preview.Message(); got != ui.PreviewLoading {
		t.Fatalf("a preview of a.png was shown for b.png: %q", got)
	}
	view.applyPreview(delivery.next(t))
	if got := view.preview.Text(); got != "Preview of b.png" {
		t.Fatalf("preview text = %q", got)
	}

	selectRow(view, 2)
	if got := view.preview.Message(); got != ui.PreviewUnavailable {
		t.Fatalf("preview of an unsupported file = %q", got)
	}
	view.list.SetSelected(2, false)
	view.refreshSourceSelection()
	if got := view.preview.Message(); got != ui.PreviewNoSelection {
		t.Fatalf("preview after clearing the selection = %q", got)
	}
}

// TestNativeViewPreviewSaysWhenItCannotBeMade pins that an image whose
// preview fails, as when its file has gone since it was checked, says there
// is none, and that an image still being checked says so until its check
// ends, when its preview is made.
func TestNativeViewPreviewSaysWhenItCannotBeMade(t *testing.T) {
	view, dispatcher := newSourcesTestView(t)
	directory := sourceDir(t, view)
	delivery := usePreviews(view, func(context.Context, string) (*image.NRGBA, error) {
		return nil, errors.New("the file has gone")
	})
	gate := useGatedInspector(view)
	view.NativeDropFiles([]string{writeViewSource(t, directory, "a.png")})
	selectRow(view, 0)
	if got := view.preview.Message(); got != ui.PreviewChecking {
		t.Fatalf("preview while the image is checked = %q", got)
	}
	gate.release <- struct{}{}
	settle(t, view, dispatcher)
	view.applyPreview(delivery.next(t))
	if got := view.preview.Message(); got != ui.PreviewUnavailable {
		t.Fatalf("preview that failed = %q", got)
	}
}
