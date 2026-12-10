//go:build windows

// The planner's rules are Windows rules: paths compare case-insensitively
// and Overwrite replaces only files whose identity it can read, which it can
// only on Windows. prepare_other_test.go pins what the package does
// elsewhere.

package output

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"

	"github.com/CyberCute-Studio/GameDevTools/internal/imageresizer/decode"
)

var policies = []Collision{CollisionRename, CollisionSkip, CollisionOverwrite}

// jobRequest builds a request for the folder and policy with Keep Source
// Format, confirming Overwrite jobs.
func jobRequest(folder string, policy Collision, sources ...Source) Request {
	return Request{
		Sources:          sources,
		Folder:           folder,
		Format:           FormatKeepSource,
		Collision:        policy,
		ConfirmOverwrite: policy == CollisionOverwrite,
	}
}

func png(path string) Source  { return Source{Path: path, Format: decode.FormatPNG} }
func jpeg(path string) Source { return Source{Path: path, Format: decode.FormatJPEG} }

// writeFile creates a file, and its folder, with the given content.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create folder for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustPrepare(t *testing.T, request Request) Plan {
	t.Helper()
	plan, err := Prepare(context.Background(), request)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	checkPlanShape(t, plan, request)
	return plan
}

func checkPlanShape(t *testing.T, plan Plan, request Request) {
	t.Helper()
	if len(plan.Items) != len(request.Sources) {
		t.Fatalf("plan has %d items for %d sources", len(plan.Items), len(request.Sources))
	}
	for index, item := range plan.Items {
		if item.Source != request.Sources[index].Path {
			t.Fatalf("item %d source = %q, want %q", index, item.Source, request.Sources[index].Path)
		}
	}
}

func assertKind(t *testing.T, err error, want Kind) *Error {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want kind %v", want)
	}
	var planErr *Error
	if !errors.As(err, &planErr) {
		t.Fatalf("error = %T (%v), want *Error with kind %v", err, err, want)
	}
	if planErr.Kind != want {
		t.Fatalf("error kind = %v, want %v (error: %v)", planErr.Kind, want, err)
	}
	return planErr
}

// expect is the planned outcome of one item: the destination's base name,
// the action, and the reason.
type expect struct {
	name   string
	action Action
	reason Reason
}

func assertItems(t *testing.T, plan Plan, want []expect) {
	t.Helper()
	if len(plan.Items) != len(want) {
		t.Fatalf("plan has %d items, want %d", len(plan.Items), len(want))
	}
	for index, item := range plan.Items {
		got := expect{name: filepath.Base(item.Destination), action: item.Action, reason: item.Reason}
		if got != want[index] {
			t.Errorf("item %d (%s) = %+v, want %+v (err: %v)", index, item.Source, got, want[index], item.Err)
		}
		if filepath.Dir(item.Destination) != plan.Folder {
			t.Errorf("item %d destination %q is outside the output folder %q", index, item.Destination, plan.Folder)
		}
		if (item.Action == ActionFail) != (item.Err != nil) {
			t.Errorf("item %d action %v carries error %v", index, item.Action, item.Err)
		}
	}
}

// materialize writes every file the plan creates or replaces, as the job
// would, so a later plan sees the earlier results. A created file must not
// exist yet.
func materialize(t *testing.T, plan Plan, run string) {
	t.Helper()
	for index, item := range plan.Items {
		content := []byte(fmt.Sprintf("%s result %d", run, index))
		switch item.Action {
		case ActionCreate:
			file, err := os.OpenFile(item.Destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				t.Fatalf("create planned %s: %v", item.Destination, err)
			}
			if _, err := file.Write(content); err != nil {
				t.Fatalf("write planned %s: %v", item.Destination, err)
			}
			if err := file.Close(); err != nil {
				t.Fatalf("close planned %s: %v", item.Destination, err)
			}
		case ActionReplace:
			if _, err := os.Lstat(item.Destination); err != nil {
				t.Fatalf("replaced destination %s does not exist: %v", item.Destination, err)
			}
			if err := os.WriteFile(item.Destination, content, 0o644); err != nil {
				t.Fatalf("replace planned %s: %v", item.Destination, err)
			}
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestEncodedFormatAndExtension(t *testing.T) {
	tests := []struct {
		option  Format
		content decode.Format
		want    decode.Format
		ext     string
	}{
		{FormatKeepSource, decode.FormatPNG, decode.FormatPNG, ".png"},
		{FormatKeepSource, decode.FormatJPEG, decode.FormatJPEG, ".jpg"},
		{FormatPNG, decode.FormatJPEG, decode.FormatPNG, ".png"},
		{FormatPNG, decode.FormatPNG, decode.FormatPNG, ".png"},
		{FormatJPEG, decode.FormatPNG, decode.FormatJPEG, ".jpg"},
		{FormatJPEG, decode.FormatJPEG, decode.FormatJPEG, ".jpg"},
	}
	for _, test := range tests {
		got := EncodedFormat(test.option, test.content)
		if got != test.want {
			t.Errorf("EncodedFormat(%q, %v) = %v, want %v", test.option, test.content, got, test.want)
		}
		if ext := Extension(got); ext != test.ext {
			t.Errorf("Extension(%v) = %q, want %q", got, ext, test.ext)
		}
	}
	if ext := Extension(decode.FormatUnknown); ext != "" {
		t.Errorf("Extension(unknown) = %q, want none", ext)
	}
}

// TestValidateFolder: Windows must resolve an output folder's path as
// written, except an extended-length path, which Windows takes verbatim; and
// the path must name a folder, not only a drive, volume, device, or server,
// where pathform.Join would put a file name straight after the volume.
func TestValidateFolder(t *testing.T) {
	tests := []struct {
		folder string
		want   error
	}{
		{`C:\Art\Resized`, nil},
		{`C:\Art\...name`, nil},
		{`\\server\share\Resized`, nil},
		{`C:\`, nil},
		{`\\server\share`, nil},
		{`\\server\share\`, nil},
		{`\\?\C:\`, nil},
		{`\\.\C:\`, nil},
		{`\\?\Volume{00000000-0000-0000-0000-000000000000}\`, nil},
		{`\\?\C:`, ErrFolderRoot},
		{`//?/C:`, ErrFolderRoot},
		{`\\.\C:`, ErrFolderRoot},
		{`\\?\Volume{00000000-0000-0000-0000-000000000000}`, ErrFolderRoot},
		{`\\.\NUL`, ErrFolderRoot},
		{`\\server`, ErrFolderRoot},
		{`\\?\`, ErrFolderRoot},
		// A share is a folder however it is spelled, and a server without a
		// share is none. pathform.VolumeName ends \\?\UNC and \??\UNC before
		// the server, and takes the server and share into \\.\UNC's.
		{`\\?\UNC\server\share`, nil},
		{`\??\UNC\server\share`, nil},
		{`//?/unc/server/share`, nil},
		{`\\.\UNC\server\share`, nil},
		{`\\.\unc\server\share\Resized`, nil},
		{`//./UNC/server/share`, nil},
		{`\\?\UNC\server`, ErrFolderRoot},
		{`\\?\UNC\server\`, ErrFolderRoot},
		{`\??\UNC\server`, ErrFolderRoot},
		{`//?/unc/server`, ErrFolderRoot},
		{`\\?\UNC`, ErrFolderRoot},
		{`\\.\UNC\server`, ErrFolderRoot},
		{`\\.\UNC\server\`, ErrFolderRoot},
		{`\\.\UNC\`, ErrFolderRoot},
		{`\\.\UNC`, ErrFolderRoot},
		{`\\.\UNC\server\share\Art.`, ErrFolderName},
		// A \??\ path that names only a volume or device has no separator
		// after its volume name, but it is no relative path: a stored one
		// must give way to the default folder rather than reset the settings.
		{`\??\C:`, ErrFolderRoot},
		{`\??\NUL`, ErrFolderRoot},
		{`\??\UNC`, ErrFolderRoot},
		{`\??\Volume{00000000-0000-0000-0000-000000000000}`, ErrFolderRoot},
		{`\??\`, ErrFolderRoot},
		{`\??C:`, ErrFolderNotAbsolute},
		{`C:`, ErrFolderNotAbsolute},
		{`C:\Art.\Resized`, ErrFolderName},
		{`C:\Art .\Resized`, ErrFolderName},
		{`C:/Art./Resized`, ErrFolderName},
		{`C:\Art\Resized.`, ErrFolderName},
		{`C:\Art\Resized `, ErrFolderName},
		{`C:\Art\Resized. `, ErrFolderName},
		{`\\.\C:\Art.\Resized`, ErrFolderName},
		// GetFullPathName drops a share's trailing period or space when
		// nothing follows the share, so the folder Prepare would check is
		// another share than the one its destinations lie in.
		{`\\server\share.`, ErrFolderName},
		{`\\server\share `, ErrFolderName},
		{`\\.\UNC\server\share.`, ErrFolderName},
		// Windows reads NUL as the device wherever it ends a path.
		{`C:\Art\NUL`, ErrFolderName},
		// Windows keeps a trailing space, two periods, or a period and a
		// space on a name a longer path leads through, so such a path names
		// the folder it spells, and Prepare creates it under that name.
		{`C:\Art \Resized`, nil},
		{`C:\Art. \Resized`, nil},
		{`C:\Art..\Resized`, nil},
		{`C:\Art...\Resized`, nil},
		{`C:\Art\NUL\Resized`, nil},
		{`\\server\share\Art \Resized`, nil},
		{`\\server\share.\Resized`, nil},
		{`\\?\C:\Art.\Resized `, nil},
		{`\??\C:\Art \Resized.`, nil},
		{`\\?\UNC\server\share\Art.`, nil},
		// Windows takes only \\?\ written with backslashes verbatim, and
		// resolves //?/ like any other device path.
		{`//?/C:/Art/Resized`, nil},
		{`//?/C:/Art /Resized`, nil},
		{`//?/C:/Art./Resized`, ErrFolderName},
		{`\\?/C:\Art\Resized.`, ErrFolderName},
		// NTFS reads a name with a colon as a stream of the file or folder
		// before it, in an extended-length path too: the first two name the
		// folders Resized and Art under other spellings, and the others
		// cannot be created.
		{`C:\Art\Resized::$INDEX_ALLOCATION`, ErrFolderName},
		{`C:\Art:$I30:$INDEX_ALLOCATION\Resized`, ErrFolderName},
		{`C:\Art\x:y`, ErrFolderName},
		{`\\?\C:\Art\x:y`, ErrFolderName},
		{`\\server\share\x:y`, ErrFolderName},
		{`\\?\UNC\server\share\x:y`, ErrFolderName},
		// No server or share name may hold a colon either, and one path gets
		// one answer however the share is spelled, though
		// pathform.VolumeName takes both names into the volume name of
		// \\server\share and \\.\UNC\server\share.
		{`\\server\share:x\Resized`, ErrFolderName},
		{`\\.\UNC\server\share:x\Resized`, ErrFolderName},
		{`//./UNC/server/share:x/Resized`, ErrFolderName},
		{`\\?\UNC\server\share:x\Resized`, ErrFolderName},
		{`\\server:x\share\Resized`, ErrFolderName},
		{`\\.\UNC\server:x\share\Resized`, ErrFolderName},
		{`\\?\UNC\server:x\share\Resized`, ErrFolderName},
		// Prepare plans into the path as pathform.Clean writes it, so the path
		// as written must resolve to that same folder. Clean keeps ".." inside
		// \\.\UNC\server\share, while Windows takes \\.\UNC as the root of
		// that spelling and resolves the path to the share x; in the other
		// spellings both read ".." alike.
		{`\\.\UNC\server\share\..\x`, ErrFolderName},
		{`//./UNC/server/share/../x`, ErrFolderName},
		{`\\.\UNC\server\share\Art\..\x`, nil},
		{`\\server\share\..\x`, nil},
		{`\\server\share\Art\..\x`, nil},
		{`C:\Art\..\Resized`, nil},
		{`C:\Art\.\Resized\`, nil},
		{`\\.\C:\Art\..\Resized`, nil},
		// A ".." where a share belongs stays in the volume name on every Go
		// release, so the path does not turn relative under Go 1.27, which
		// would reset the settings file. It names no plain share, so it is
		// refused, and a stored one gives way to the default folder.
		{`\\server\..\x`, ErrFolderRoot},
		{`//server/../x`, ErrFolderRoot},
		{`\\server\..`, ErrFolderName},
		{`\\.\UNC\server\..\x`, ErrFolderName},
		{`\\?\..\x`, ErrFolderRoot},
		{`\??\..\x`, ErrFolderRoot},
		// A device path holds folders only on a drive, a volume named by its
		// GUID, or a share, in every spelling; any other device, such as a
		// named pipe, a mailslot, a serial port, or an NT device path, holds
		// none, and creating the folder would open the device.
		{`\\?\c:\Art\Resized`, nil},
		{`\\.\C:\Art\Resized`, nil},
		{`\\?\Volume{00000000-0000-0000-0000-000000000000}\Resized`, nil},
		{`\\.\volume{00000000-0000-0000-0000-000000000000}\Resized`, nil},
		{`\\.\pipe\x`, ErrFolderRoot},
		{`//./pipe/x`, ErrFolderRoot},
		{`\\?\pipe\x`, ErrFolderRoot},
		{`\??\pipe\x`, ErrFolderRoot},
		{`//?/pipe/x`, ErrFolderRoot},
		{`\\.\mailslot\x`, ErrFolderRoot},
		{`\\.\COM1\x`, ErrFolderRoot},
		{`\\.\C\x`, ErrFolderRoot},
		{`\\.\Volume{}\x`, ErrFolderRoot},
		{`\\?\GLOBALROOT\Device\HarddiskVolume1\Resized`, ErrFolderRoot},
	}
	for _, test := range tests {
		if err := ValidateFolder(test.folder); !errors.Is(err, test.want) || (err == nil) != (test.want == nil) {
			t.Errorf("ValidateFolder(%q) = %v, want %v", test.folder, err, test.want)
		}
	}
}

func TestPathKey(t *testing.T) {
	if PathKey(`C:\In\photo.PNG`) != PathKey(`c:\in\.\PHOTO.png`) {
		t.Fatal("paths differing in letter case and a . element have different keys")
	}
	if PathKey(`C:\In\a.png`) == PathKey(`C:\In\b.png`) {
		t.Fatal("two files share a key")
	}
	// Spellings Windows resolves to one name share a key; a name Windows
	// takes verbatim keeps the trailing period it would otherwise drop.
	// Windows takes only \\?\ written with backslashes verbatim, and resolves
	// the prefix written with a forward slash like a device path.
	for _, alias := range []string{`\\?\C:\In\photo.png`, `C:/In/photo.png`, `C:\In\photo.png `, `C:\In\photo.png.`, `//?/C:/In/photo.png`,
		`\??\C:\In\photo.png`, `\\.\C:\In\photo.png`, `\\.\C:\In\photo.png.`, `//./C:/In/photo.png`,
		`//?/C:/In/photo.png.`, `\\?/C:\In\photo.png .`, `/\?\C:\In\photo.png.`, `C:\In\sub\..\photo.png`, `C:\In\\photo.png`} {
		if PathKey(alias) != PathKey(`C:\In\photo.png`) {
			t.Errorf("PathKey(%q) = %q, want the key of C:\\In\\photo.png, %q", alias, PathKey(alias), PathKey(`C:\In\photo.png`))
		}
	}
	for _, alias := range []string{`\\?\UNC\server\share\photo.png`, `\??\UNC\server\share\photo.png`, `\\.\UNC\server\share\photo.png`,
		`//?/UNC/server/share/photo.png.`} {
		if PathKey(alias) != PathKey(`\\server\share\photo.png`) {
			t.Errorf("PathKey(%q) = %q, want the key of the share path, %q", alias, PathKey(alias), PathKey(`\\server\share\photo.png`))
		}
	}
	if PathKey(`\\?\C:\In\photo.png.`) == PathKey(`C:\In\photo.png`) {
		t.Error("a verbatim name with a trailing period shares the key of the name without it")
	}
	// Go holds a name with an unpaired surrogate, which NTFS accepts, in
	// WTF-8. Two such names differ in bytes that are not valid UTF-8, which
	// keep their keys apart while the letters around them still fold.
	high, low := "\xed\xa0\x80", "\xed\xb0\x80"
	if PathKey(`C:\In\`+high+".png") == PathKey(`C:\In\`+low+".png") {
		t.Fatal("names that differ in an unpaired surrogate share a key")
	}
	if PathKey(`C:\In\`+high+".png") == PathKey(`C:\In\`+strings.Repeat("\uFFFD", 3)+".png") {
		t.Fatal("an unpaired surrogate shares a key with replacement characters")
	}
	if PathKey(`C:\In\x`+high+".png") != PathKey(`c:\in\X`+high+".PNG") {
		t.Fatal("letter case does not fold around an unpaired surrogate")
	}
}

// TestPrepareKeepsApartNamesWithDifferentSurrogates: two sources whose names
// differ only in unpaired surrogates produce two destinations, so a Skip job
// saves both rather than deferring one to the other.
func TestPrepareKeepsApartNamesWithDifferentSurrogates(t *testing.T) {
	high, low := "\xed\xa0\x80", "\xed\xb0\x80"
	plan := mustPrepare(t, jobRequest(t.TempDir(), CollisionSkip,
		png(filepath.Join(t.TempDir(), high+".png")), png(filepath.Join(t.TempDir(), low+".png"))))
	assertItems(t, plan, []expect{{high + ".png", ActionCreate, ReasonNone}, {low + ".png", ActionCreate, ReasonNone}})
	materialize(t, plan, "result")
}

// TestPrepareNumbersNamesWithDifferentSurrogatesApart: the Rename search for
// a name resumes past the numbers an earlier item with the same name passed
// over, and two names that differ only in unpaired surrogates are not the
// same name, so each takes its own first unused number.
func TestPrepareNumbersNamesWithDifferentSurrogatesApart(t *testing.T) {
	high, low := "\xed\xa0\x80", "\xed\xb0\x80"
	out := t.TempDir()
	// Both sources lie in the output folder, so neither result may take its
	// natural name.
	plan := mustPrepare(t, jobRequest(out, CollisionRename,
		png(filepath.Join(out, "x"+high+".png")), png(filepath.Join(out, "x"+low+".png"))))
	assertItems(t, plan, []expect{
		{"x" + high + "_2.png", ActionCreate, ReasonSource},
		{"x" + low + "_2.png", ActionCreate, ReasonSource},
	})
	materialize(t, plan, "result")
}

// TestPrepareNamesDestinationsAfterSources pins RSZ-022 and RSZ-023: each
// result keeps its source's base name, with the extension of the format it
// is encoded in, and Keep Source Format follows the detected content rather
// than the source's extension.
func TestPrepareNamesDestinationsAfterSources(t *testing.T) {
	in := t.TempDir()
	sources := []Source{
		png(filepath.Join(in, "hero.png")),
		jpeg(filepath.Join(in, "Sky.JPEG")),
		jpeg(filepath.Join(in, "map.tiles.jpg")),
		jpeg(filepath.Join(in, "mislabeled.png")),
	}
	tests := []struct {
		format  Format
		names   []string
		formats []decode.Format
	}{
		{
			format:  FormatKeepSource,
			names:   []string{"hero.png", "Sky.jpg", "map.tiles.jpg", "mislabeled.jpg"},
			formats: []decode.Format{decode.FormatPNG, decode.FormatJPEG, decode.FormatJPEG, decode.FormatJPEG},
		},
		{
			format:  FormatPNG,
			names:   []string{"hero.png", "Sky.png", "map.tiles.png", "mislabeled.png"},
			formats: []decode.Format{decode.FormatPNG, decode.FormatPNG, decode.FormatPNG, decode.FormatPNG},
		},
		{
			format:  FormatJPEG,
			names:   []string{"hero.jpg", "Sky.jpg", "map.tiles.jpg", "mislabeled.jpg"},
			formats: []decode.Format{decode.FormatJPEG, decode.FormatJPEG, decode.FormatJPEG, decode.FormatJPEG},
		},
	}
	for _, test := range tests {
		t.Run(string(test.format), func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			request := jobRequest(out, CollisionRename, sources...)
			request.Format = test.format
			plan := mustPrepare(t, request)
			if plan.Folder != out {
				t.Fatalf("Folder = %q, want %q", plan.Folder, out)
			}
			want := make([]expect, len(test.names))
			for index, name := range test.names {
				want[index] = expect{name: name, action: ActionCreate, reason: ReasonNone}
			}
			assertItems(t, plan, want)
			for index, item := range plan.Items {
				if item.Format != test.formats[index] {
					t.Errorf("item %d format = %v, want %v", index, item.Format, test.formats[index])
				}
				if item.Renamed() {
					t.Errorf("item %d reports a rename for its natural name", index)
				}
			}
		})
	}
}

// TestPrepareNamesDestinationsAsWindowsResolvesSources: a source listed
// with trailing periods or spaces Windows drops is the file without them, so
// its result takes the name that file's result takes, and in the source's
// own folder is protected as that file.
func TestPrepareNamesDestinationsAsWindowsResolvesSources(t *testing.T) {
	in := t.TempDir()
	for _, listed := range []string{"photo.png.", "photo.png ", "photo.png. ."} {
		plan := mustPrepare(t, jobRequest(t.TempDir(), CollisionRename, png(filepath.Join(in, listed))))
		assertItems(t, plan, []expect{{"photo.png", ActionCreate, ReasonNone}})
		plan = mustPrepare(t, jobRequest(in, CollisionRename, png(filepath.Join(in, listed))))
		assertItems(t, plan, []expect{{"photo_2.png", ActionCreate, ReasonSource}})
	}
}

// TestPrepareCreatesTheOutputFolder pins RSZ-030: a missing output folder,
// including missing parents, is created before planning.
func TestPrepareCreatesTheOutputFolder(t *testing.T) {
	out := filepath.Join(t.TempDir(), "a", "b", "Resized")
	plan := mustPrepare(t, jobRequest(out+string(filepath.Separator), CollisionRename,
		png(filepath.Join(t.TempDir(), "x.png"))))
	if plan.Folder != out {
		t.Fatalf("Folder = %q, want the cleaned %q", plan.Folder, out)
	}
	info, err := os.Stat(out)
	if err != nil || !info.IsDir() {
		t.Fatalf("output folder after Prepare: %v, %v", info, err)
	}
	assertItems(t, plan, []expect{{"x.png", ActionCreate, ReasonNone}})
}

func TestPrepareRejectsInvalidRequests(t *testing.T) {
	in := t.TempDir()
	root := filepath.VolumeName(in) + string(filepath.Separator)
	valid := png(filepath.Join(in, "hero.png"))
	tests := []struct {
		name   string
		mutate func(*Request)
		want   error
	}{
		{name: "relative folder", mutate: func(r *Request) { r.Folder = "Resized" }, want: ErrFolderNotAbsolute},
		{name: "empty folder", mutate: func(r *Request) { r.Folder = "" }, want: ErrFolderEmpty},
		{name: "NUL in folder", mutate: func(r *Request) { r.Folder += "\x00" }, want: ErrFolderText},
		// The persisted options refuse the replacement character a lossy
		// conversion leaves, and so does the planner.
		{name: "replacement character in folder", mutate: func(r *Request) { r.Folder += string(utf8.RuneError) }, want: ErrFolderText},
		// Windows would create and check the folder without the trailing
		// characters while its destinations would lie in one with them.
		{name: "folder ending in a space", mutate: func(r *Request) { r.Folder += " " }, want: ErrFolderName},
		{name: "folder ending in a period", mutate: func(r *Request) { r.Folder += "." }, want: ErrFolderName},
		{name: "folder ending in periods and a separator", mutate: func(r *Request) { r.Folder += `..\` }, want: ErrFolderName},
		// Windows can remove a trailing period from a name a longer path
		// leads through, so the path may lead to another folder.
		{name: "parent ending in a period", mutate: func(r *Request) {
			r.Folder = filepath.Join(filepath.Dir(r.Folder), "sub.", "out")
		}, want: ErrFolderName},
		// A volume without its root folder's separator is no folder, and
		// joining a file name to it gives \\?\C:x.png.
		{name: "extended-length volume", mutate: func(r *Request) { r.Folder = `\\?\` + filepath.VolumeName(in) }, want: ErrFolderRoot},
		// A server without a share is no folder either, however it is
		// spelled; it is refused here rather than failing as a folder that
		// cannot be created.
		{name: "extended-length server", mutate: func(r *Request) { r.Folder = `\\?\UNC\server` }, want: ErrFolderRoot},
		// A named pipe is no folder, and creating one there would connect to
		// the program serving the pipe.
		{name: "named pipe", mutate: func(r *Request) { r.Folder = `\\.\pipe\GameDevTools-` + filepath.Base(in) }, want: ErrFolderRoot},
		{name: "unknown policy", mutate: func(r *Request) { r.Collision = "delete" }},
		{name: "empty policy", mutate: func(r *Request) { r.Collision = "" }},
		{name: "unknown format", mutate: func(r *Request) { r.Format = "gif" }},
		{name: "empty format", mutate: func(r *Request) { r.Format = "" }},
		{name: "no sources", mutate: func(r *Request) { r.Sources = nil }, want: ErrNoSources},
		{name: "relative source", mutate: func(r *Request) { r.Sources = append(r.Sources, png("hero.png")) }},
		{name: "empty source", mutate: func(r *Request) { r.Sources = append(r.Sources, png("")) }},
		{name: "NUL in source", mutate: func(r *Request) { r.Sources = append(r.Sources, png(valid.Path+"\x00.png")) }},
		{name: "root source", mutate: func(r *Request) { r.Sources = append(r.Sources, png(root)) }},
		// The result is named after the source as Windows resolves it, and
		// these resolve to devices, \\.\photo.png and \\.\NUL, which leave no
		// file name to give it.
		{name: "source resolving past its drive", mutate: func(r *Request) {
			r.Sources = append(r.Sources, png(`\\.\`+filepath.VolumeName(in)+`\..\photo.png`))
		}},
		{name: "source named as a device", mutate: func(r *Request) { r.Sources = append(r.Sources, png(filepath.Join(in, "NUL"))) }},
		{name: "unknown source format", mutate: func(r *Request) {
			r.Sources = append(r.Sources, Source{Path: filepath.Join(in, "a.png"), Format: decode.FormatUnknown})
		}},
		{name: "relative protected path", mutate: func(r *Request) { r.Protected = []string{"hero.gif"} }},
		{name: "NUL in protected path", mutate: func(r *Request) { r.Protected = []string{valid.Path + "\x00"} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			request := jobRequest(out, CollisionRename, valid)
			test.mutate(&request)
			plan, err := Prepare(context.Background(), request)
			assertKind(t, err, KindValidation)
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			if plan.Items != nil {
				t.Fatalf("a rejected request returned %d items", len(plan.Items))
			}
			if _, statErr := os.Stat(out); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("a rejected request touched the output folder: %v", statErr)
			}
		})
	}
}

// TestPrepareRequiresOverwriteConfirmation pins the RSZ-025 Overwrite rule:
// an Overwrite job is refused without its explicit confirmation, before the
// filesystem is touched.
func TestPrepareRequiresOverwriteConfirmation(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	source := png(filepath.Join(t.TempDir(), "hero.png"))
	request := jobRequest(out, CollisionOverwrite, source)
	request.ConfirmOverwrite = false
	_, err := Prepare(context.Background(), request)
	assertKind(t, err, KindConfirmation)
	if !errors.Is(err, ErrOverwriteUnconfirmed) {
		t.Fatalf("error = %v, want ErrOverwriteUnconfirmed", err)
	}
	if _, statErr := os.Stat(out); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("an unconfirmed job touched the output folder: %v", statErr)
	}

	request.ConfirmOverwrite = true
	assertItems(t, mustPrepare(t, request), []expect{{"hero.png", ActionCreate, ReasonNone}})

	// The confirmation means nothing to the other policies.
	for _, policy := range []Collision{CollisionRename, CollisionSkip} {
		for _, confirmed := range []bool{false, true} {
			request := jobRequest(out, policy, source)
			request.ConfirmOverwrite = confirmed
			assertItems(t, mustPrepare(t, request), []expect{{"hero.png", ActionCreate, ReasonNone}})
		}
	}
}

// faultyFiles wraps the real filesystem with injectable failures.
type faultyFiles struct {
	osFiles
	mkdirAll func(path string) error
	stat     func(path string) (fs.FileInfo, error)
	lstat    func(path string) (fs.FileInfo, error)
	identity func(path string) (identity, error)
	entry    func(path string) (entry, error)
}

func (f faultyFiles) MkdirAll(path string) error {
	if f.mkdirAll != nil {
		return f.mkdirAll(path)
	}
	return f.osFiles.MkdirAll(path)
}

func (f faultyFiles) Stat(path string) (fs.FileInfo, error) {
	if f.stat != nil {
		return f.stat(path)
	}
	return f.osFiles.Stat(path)
}

func (f faultyFiles) Lstat(path string) (fs.FileInfo, error) {
	if f.lstat != nil {
		return f.lstat(path)
	}
	return f.osFiles.Lstat(path)
}

func (f faultyFiles) Identity(path string) (identity, error) {
	if f.identity != nil {
		return f.identity(path)
	}
	return f.osFiles.Identity(path)
}

func (f faultyFiles) Entry(path string) (entry, error) {
	if f.entry != nil {
		return f.entry(path)
	}
	return f.osFiles.Entry(path)
}

// fakeInfo describes a file that exists only in a test.
type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

func TestPrepareReportsUnusableFolders(t *testing.T) {
	source := png(filepath.Join(t.TempDir(), "hero.png"))

	// A file standing where the folder, or a folder holding it, should be
	// is reported as ErrNotFolder, as the sentinel documents.
	t.Run("blocked by a file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "not-a-folder")
		writeFile(t, blocker, "file")
		_, err := Prepare(context.Background(), jobRequest(blocker, CollisionRename, source))
		assertKind(t, err, KindFolder)
		if !errors.Is(err, ErrNotFolder) {
			t.Fatalf("error = %v, want ErrNotFolder", err)
		}
		if readFile(t, blocker) != "file" {
			t.Fatal("the blocking file was changed")
		}
	})

	t.Run("blocked parent", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "not-a-folder")
		writeFile(t, blocker, "file")
		for _, folder := range []string{filepath.Join(blocker, "out"), filepath.Join(blocker, "a", "b", "out")} {
			_, err := Prepare(context.Background(), jobRequest(folder, CollisionRename, source))
			assertKind(t, err, KindFolder)
			if !errors.Is(err, ErrNotFolder) {
				t.Fatalf("%s: error = %v, want ErrNotFolder", folder, err)
			}
		}
	})

	// On Windows the ENOTDIR os.MkdirAll reports for a file in the way is
	// ERROR_PATH_NOT_FOUND, which a missing drive, share, or folder reports
	// too, so only a file found on the folder's path is in the way.
	t.Run("path not found", func(t *testing.T) {
		files := faultyFiles{mkdirAll: func(path string) error {
			return &fs.PathError{Op: "mkdir", Path: path, Err: windows.ERROR_PATH_NOT_FOUND}
		}}
		folder := filepath.Join(t.TempDir(), "gone", "out")
		_, err := prepare(context.Background(), jobRequest(folder, CollisionRename, source), files)
		assertKind(t, err, KindFolder)
		if errors.Is(err, ErrNotFolder) {
			t.Fatalf("a path that cannot be found is reported as a file in the way: %v", err)
		}
	})

	t.Run("permission", func(t *testing.T) {
		files := faultyFiles{mkdirAll: func(path string) error {
			return &fs.PathError{Op: "mkdir", Path: path, Err: fs.ErrPermission}
		}}
		_, err := prepare(context.Background(), jobRequest(filepath.Join(t.TempDir(), "out"), CollisionRename, source), files)
		assertKind(t, err, KindFolder)
		if !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("error = %v, want a permission failure", err)
		}
		if errors.Is(err, ErrNotFolder) {
			t.Fatalf("a permission failure is reported as ErrNotFolder: %v", err)
		}
	})

	t.Run("not a folder", func(t *testing.T) {
		files := faultyFiles{
			mkdirAll: func(string) error { return nil },
			stat:     func(path string) (fs.FileInfo, error) { return fakeInfo{name: filepath.Base(path)}, nil },
		}
		_, err := prepare(context.Background(), jobRequest(filepath.Join(t.TempDir(), "out"), CollisionRename, source), files)
		assertKind(t, err, KindFolder)
		if !errors.Is(err, ErrNotFolder) {
			t.Fatalf("error = %v, want ErrNotFolder", err)
		}
	})

	t.Run("unreadable folder", func(t *testing.T) {
		files := faultyFiles{stat: func(path string) (fs.FileInfo, error) {
			return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrPermission}
		}}
		_, err := prepare(context.Background(), jobRequest(t.TempDir(), CollisionRename, source), files)
		assertKind(t, err, KindFolder)
	})
}

// TestCheckFolderFindsAFolderThatHasGone: a plan's output folder that is
// still there passes, while one removed since, or replaced by a file, fails
// as Prepare fails a folder lost while it plans, and nothing is created.
func TestCheckFolderFindsAFolderThatHasGone(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "out")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckFolder(folder); err != nil {
		t.Fatalf("CheckFolder of a folder = %v", err)
	}
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	err := CheckFolder(folder)
	assertKind(t, err, KindFolder)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want a missing folder", err)
	}
	if _, statErr := os.Stat(folder); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("CheckFolder created the folder: %v", statErr)
	}
	writeFile(t, folder, "file")
	if err := CheckFolder(folder); !errors.Is(err, ErrNotFolder) {
		t.Fatalf("CheckFolder of a file = %v, want ErrNotFolder", err)
	}
}

// TestPrepareSameNameFromDifferentFolders pins RSZ-024 and AC-R08: sources
// that would produce the same destination never share it. The first keeps
// the name; Rename and Overwrite number the others deterministically, and
// Skip defers them to it. Names compare case-insensitively, as Windows paths
// do.
func TestPrepareSameNameFromDifferentFolders(t *testing.T) {
	sources := []Source{
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "x.png")),
		jpeg(filepath.Join(t.TempDir(), "X.PNG")),
	}
	want := map[Collision][]expect{
		CollisionRename: {
			{"x.png", ActionCreate, ReasonNone},
			{"x_2.png", ActionCreate, ReasonDuplicate},
			{"X.jpg", ActionCreate, ReasonNone},
		},
		CollisionSkip: {
			{"x.png", ActionCreate, ReasonNone},
			{"x.png", ActionDefer, ReasonDuplicate},
			{"X.jpg", ActionCreate, ReasonNone},
		},
		CollisionOverwrite: {
			{"x.png", ActionCreate, ReasonNone},
			{"x_2.png", ActionCreate, ReasonDuplicate},
			{"X.jpg", ActionCreate, ReasonNone},
		},
	}
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			out := t.TempDir()
			request := jobRequest(out, policy, sources...)
			plan := mustPrepare(t, request)
			assertItems(t, plan, want[policy])
			for index, owner := range []int{-1, 0, -1} {
				if got := plan.Items[index].DuplicateOf; got != owner {
					t.Fatalf("item %d DuplicateOf = %d, want %d", index, got, owner)
				}
			}

			// With PNG output, the third source's name differs from the
			// others only in letter case.
			request.Format = FormatPNG
			plan = mustPrepare(t, request)
			if policy == CollisionSkip {
				assertItems(t, plan, []expect{
					{"x.png", ActionCreate, ReasonNone},
					{"x.png", ActionDefer, ReasonDuplicate},
					{"X.png", ActionDefer, ReasonDuplicate},
				})
				return
			}
			assertItems(t, plan, []expect{
				{"x.png", ActionCreate, ReasonNone},
				{"x_2.png", ActionCreate, ReasonDuplicate},
				{"X_3.png", ActionCreate, ReasonDuplicate},
			})
		})
	}
}

// TestPlanSuccessor: a Skip job defers a duplicate to the earlier item that
// creates the name, rather than skipping it outright, so when that item
// does not write it, the plan names the duplicate that creates it instead,
// in job order (RSZ-024). An item skipped because the name exists waits on
// nothing.
func TestPlanSuccessor(t *testing.T) {
	out := t.TempDir()
	writeFile(t, filepath.Join(out, "z.png"), "earlier")
	sources := []Source{
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "y.png")),
		png(filepath.Join(t.TempDir(), "X.png")),
		png(filepath.Join(t.TempDir(), "Y.png")),
		png(filepath.Join(t.TempDir(), "z.png")),
	}
	plan := mustPrepare(t, jobRequest(out, CollisionSkip, sources...))
	assertItems(t, plan, []expect{
		{"x.png", ActionCreate, ReasonNone},
		{"x.png", ActionDefer, ReasonDuplicate},
		{"y.png", ActionCreate, ReasonNone},
		{"X.png", ActionDefer, ReasonDuplicate},
		{"Y.png", ActionDefer, ReasonDuplicate},
		{"z.png", ActionSkip, ReasonExists},
	})
	for index, owner := range []int{-1, 0, -1, 0, 2, -1} {
		if got := plan.Items[index].DuplicateOf; got != owner {
			t.Errorf("item %d DuplicateOf = %d, want %d", index, got, owner)
		}
	}
	successors := map[int]int{0: 1, 1: 3, 2: 4}
	// The links are made with the plan, so Successor answers in constant
	// time without walking the items, however many fail.
	linked := plan
	linked.Items = nil
	for index := -1; index <= len(plan.Items); index++ {
		want, wantOK := successors[index]
		for _, plan := range []Plan{plan, linked} {
			if got, ok := plan.Successor(index); got != want || ok != wantOK {
				t.Errorf("Successor(%d) = %d, %v, want %d, %v", index, got, ok, want, wantOK)
			}
		}
	}

	// Rename and Overwrite give every duplicate a name of its own, so no
	// item waits on another.
	for _, policy := range []Collision{CollisionRename, CollisionOverwrite} {
		plan := mustPrepare(t, jobRequest(t.TempDir(), policy, sources...))
		for index := range plan.Items {
			if next, ok := plan.Successor(index); ok {
				t.Errorf("%s: Successor(%d) = %d, want none", policy, index, next)
			}
		}
	}
}

// TestPrepareExistingDestinations pins RSZ-025 and AC-R09/AC-R10: an
// existing destination is renamed around, skipped, or — only under a
// confirmed Overwrite and only when it is a file — replaced.
func TestPrepareExistingDestinations(t *testing.T) {
	in := t.TempDir()
	sources := []Source{
		png(filepath.Join(in, "x.png")),
		png(filepath.Join(in, "folder.png")),
		png(filepath.Join(in, "new.png")),
	}
	want := map[Collision][]expect{
		CollisionRename: {
			{"x_2.png", ActionCreate, ReasonExists},
			{"folder_2.png", ActionCreate, ReasonExists},
			{"new.png", ActionCreate, ReasonNone},
		},
		CollisionSkip: {
			{"x.png", ActionSkip, ReasonExists},
			{"folder.png", ActionSkip, ReasonExists},
			{"new.png", ActionCreate, ReasonNone},
		},
		CollisionOverwrite: {
			{"x.png", ActionReplace, ReasonNone},
			{"folder_2.png", ActionCreate, ReasonExists},
			{"new.png", ActionCreate, ReasonNone},
		},
	}
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			out := t.TempDir()
			writeFile(t, filepath.Join(out, "x.png"), "earlier")
			if err := os.Mkdir(filepath.Join(out, "folder.png"), 0o755); err != nil {
				t.Fatalf("create folder destination: %v", err)
			}
			plan := mustPrepare(t, jobRequest(out, policy, sources...))
			assertItems(t, plan, want[policy])
			if got := plan.Items[0].Renamed(); got != (policy == CollisionRename) {
				t.Fatalf("Renamed() = %v under %s", got, policy)
			}
			if readFile(t, filepath.Join(out, "x.png")) != "earlier" {
				t.Fatal("planning changed an existing destination")
			}
		})
	}
}

// TestPrepareTreatsStoredFilesAsFiles: since Go 1.23, os.Lstat reports a
// file with a reparse point other than a symbolic link, such as every file
// OneDrive keeps in sync, as irregular. Such a file is still a file that a
// confirmed Overwrite replaces; an irregular entry that is a link or a
// folder is not, and one that cannot be listed, irregular or not, cannot be
// proven to be one. One listing of the entry tells both whether it is a file
// and whether its folder lists it under the destination's own name.
func TestPrepareTreatsStoredFilesAsFiles(t *testing.T) {
	irregular := func(mode fs.FileMode) func(string) (fs.FileInfo, error) {
		return func(path string) (fs.FileInfo, error) {
			info, err := os.Lstat(path)
			if err != nil {
				return nil, err
			}
			return fakeInfo{name: info.Name(), mode: mode}, nil
		}
	}
	renamed := map[Collision]expect{
		CollisionRename:    {"x_2.png", ActionCreate, ReasonExists},
		CollisionSkip:      {"x.png", ActionSkip, ReasonExists},
		CollisionOverwrite: {"x_2.png", ActionCreate, ReasonExists},
	}
	replaced := map[Collision]expect{
		CollisionRename:    {"x_2.png", ActionCreate, ReasonExists},
		CollisionSkip:      {"x.png", ActionSkip, ReasonExists},
		CollisionOverwrite: {"x.png", ActionReplace, ReasonNone},
	}
	// An entry its folder cannot list cannot be proven to be the file with
	// the destination's name, so Overwrite renames it as unverified rather
	// than as a file that exists.
	unverified := map[Collision]expect{
		CollisionRename:    {"x_2.png", ActionCreate, ReasonExists},
		CollisionSkip:      {"x.png", ActionSkip, ReasonExists},
		CollisionOverwrite: {"x_2.png", ActionCreate, ReasonUnverified},
	}
	tests := []struct {
		name   string
		mode   fs.FileMode
		listed func(string) (entry, error)
		want   map[Collision]expect
	}{
		{
			name:   "placeholder",
			mode:   fs.ModeIrregular,
			listed: func(string) (entry, error) { return entry{name: "x.png", file: true}, nil },
			want:   replaced,
		},
		{
			name:   "regular file listed in another letter case",
			mode:   0,
			listed: func(string) (entry, error) { return entry{name: "X.PNG", file: true}, nil },
			want:   replaced,
		},
		{
			name:   "link",
			mode:   fs.ModeIrregular,
			listed: func(string) (entry, error) { return entry{name: "x.png"}, nil },
			want:   renamed,
		},
		{
			name:   "file listed under another name",
			mode:   fs.ModeIrregular,
			listed: func(string) (entry, error) { return entry{name: "x-long-name.png", file: true}, nil },
			want:   renamed,
		},
		{
			name: "unlistable",
			mode: fs.ModeIrregular,
			listed: func(path string) (entry, error) {
				return entry{}, &fs.PathError{Op: "find", Path: path, Err: fs.ErrPermission}
			},
			want: unverified,
		},
		{
			name: "unlistable regular file",
			mode: 0,
			listed: func(path string) (entry, error) {
				return entry{}, &fs.PathError{Op: "find", Path: path, Err: fs.ErrPermission}
			},
			want: unverified,
		},
		{
			name: "irregular folder",
			mode: fs.ModeIrregular | fs.ModeDir,
			listed: func(string) (entry, error) {
				return entry{name: "x.png", file: true}, errors.New("a folder must not be listed as a possible file")
			},
			want: renamed,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			out := t.TempDir()
			destination := filepath.Join(out, "x.png")
			writeFile(t, destination, "earlier")
			for _, policy := range policies {
				inspections := 0
				files := faultyFiles{
					lstat: func(path string) (fs.FileInfo, error) {
						if strings.EqualFold(path, destination) {
							return irregular(test.mode)(path)
						}
						return os.Lstat(path)
					},
					entry: func(path string) (entry, error) {
						inspections++
						return test.listed(path)
					},
				}
				plan, err := prepare(context.Background(), jobRequest(out, policy, png(filepath.Join(t.TempDir(), "x.png"))), files)
				if err != nil {
					t.Fatalf("%s: prepare: %v", policy, err)
				}
				assertItems(t, plan, []expect{test.want[policy]})
				// Only Overwrite replaces, so only it lists the entry, once,
				// and never for a folder.
				want := 0
				if policy == CollisionOverwrite && !test.mode.IsDir() {
					want = 1
				}
				if inspections != want {
					t.Fatalf("%s listed the entry %d times, want %d", policy, inspections, want)
				}
			}
		})
	}
}

// TestPrepareListsEachDestinationOnce: items of a confirmed Overwrite job
// that share a natural destination it does not replace, here a file the name
// reaches only as another entry's name, list the entry once, as they read
// its type and identity once, rather than once per item, which on a share
// is a round trip each.
func TestPrepareListsEachDestinationOnce(t *testing.T) {
	out := t.TempDir()
	writeFile(t, filepath.Join(out, "x.png"), "earlier")
	listings := 0
	files := faultyFiles{entry: func(path string) (entry, error) {
		listings++
		return entry{name: "x-long-name.png", file: true}, nil
	}}
	var sources []Source
	var want []expect
	for index := 0; index < 5; index++ {
		sources = append(sources, png(filepath.Join(t.TempDir(), "x.png")))
		want = append(want, expect{fmt.Sprintf("x_%d.png", index+2), ActionCreate, ReasonExists})
	}
	plan, err := prepare(context.Background(), jobRequest(out, CollisionOverwrite, sources...), files)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	assertItems(t, plan, want)
	if listings != 1 {
		t.Fatalf("listed the shared destination %d times, want once", listings)
	}
}

// TestPrepareNeverTargetsSources pins RSZ-026 and AC-R07 with the output
// folder holding the sources themselves: no policy plans onto a source.
// Rename and Overwrite rename the result, and Skip skips it.
func TestPrepareNeverTargetsSources(t *testing.T) {
	want := map[Collision][]expect{
		CollisionRename: {
			{"a_2.png", ActionCreate, ReasonSource},
			{"b_2.jpg", ActionCreate, ReasonSource},
			{"c.jpg", ActionCreate, ReasonNone},
		},
		CollisionSkip: {
			{"a.png", ActionSkip, ReasonSource},
			{"b.jpg", ActionSkip, ReasonSource},
			{"c.jpg", ActionCreate, ReasonNone},
		},
		CollisionOverwrite: {
			{"a_2.png", ActionCreate, ReasonSource},
			{"b_2.jpg", ActionCreate, ReasonSource},
			{"c.jpg", ActionCreate, ReasonNone},
		},
	}
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			folder := t.TempDir()
			sources := []Source{
				png(filepath.Join(folder, "a.png")),
				jpeg(filepath.Join(folder, "b.jpg")),
				jpeg(filepath.Join(folder, "c.jpeg")),
			}
			for _, source := range sources {
				writeFile(t, source.Path, "original "+filepath.Base(source.Path))
			}
			plan := mustPrepare(t, jobRequest(folder, policy, sources...))
			assertItems(t, plan, want[policy])
			materialize(t, plan, "run")
			for _, source := range sources {
				if got := readFile(t, source.Path); got != "original "+filepath.Base(source.Path) {
					t.Fatalf("source %s was overwritten: %q", source.Path, got)
				}
			}

			// A re-run of an Overwrite job replaces the result with its
			// natural name, and saves a renamed result under the next unused
			// name: the planner cannot tell an earlier result from an
			// original that has a numbered name.
			if policy == CollisionOverwrite {
				again := mustPrepare(t, jobRequest(folder, policy, sources...))
				assertItems(t, again, []expect{
					{"a_3.png", ActionCreate, ReasonSource},
					{"b_3.jpg", ActionCreate, ReasonSource},
					{"c.jpg", ActionReplace, ReasonNone},
				})
			}
		})
	}
}

// TestPrepareProtectsListedSourcesItDoesNotProcess pins RSZ-026 and NFR-020
// for files listed as sources that the job does not resize, such as one too
// large to process: no policy plans a result onto one, by its natural or a
// numbered name, whether or not it still exists.
func TestPrepareProtectsListedSourcesItDoesNotProcess(t *testing.T) {
	want := map[Collision][]expect{
		CollisionRename: {
			{"hero_3.png", ActionCreate, ReasonSource},
			{"gone_2.png", ActionCreate, ReasonSource},
			{"new.png", ActionCreate, ReasonNone},
		},
		CollisionSkip: {
			{"hero.png", ActionSkip, ReasonSource},
			{"gone.png", ActionSkip, ReasonSource},
			{"new.png", ActionCreate, ReasonNone},
		},
		CollisionOverwrite: {
			{"hero_3.png", ActionCreate, ReasonSource},
			{"gone_2.png", ActionCreate, ReasonSource},
			{"new.png", ActionCreate, ReasonNone},
		},
	}
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			out := t.TempDir()
			protected := []string{
				filepath.Join(out, "HERO.png"),
				filepath.Join(out, "hero_2.png"),
				filepath.Join(out, "gone.png"),
			}
			writeFile(t, protected[0], "too large to resize")
			writeFile(t, protected[1], "corrupt")
			in := t.TempDir()
			request := jobRequest(out, policy,
				png(filepath.Join(in, "hero.png")),
				png(filepath.Join(in, "gone.png")),
				png(filepath.Join(in, "new.png")),
			)
			request.Protected = protected
			plan := mustPrepare(t, request)
			assertItems(t, plan, want[policy])
			materialize(t, plan, "run")
			if readFile(t, protected[0]) != "too large to resize" || readFile(t, protected[1]) != "corrupt" {
				t.Fatal("a listed source the job does not process was overwritten")
			}
		})
	}
}

// TestPrepareProtectsSourcesThatNoLongerExist: a listed source that has
// disappeared still keeps its path; nothing is planned onto it, even when
// the output folder spells the source's folder as an extended-length path,
// in either spelling of the prefix, or as a device path, or the source is
// listed with a trailing space Windows drops, or through a //?/ prefix,
// which Windows resolves, with a trailing period it drops. A protected path
// spelled that way keeps its path too.
func TestPrepareProtectsSourcesThatNoLongerExist(t *testing.T) {
	folder := t.TempDir()
	for _, spelling := range []struct{ folder, source string }{
		{folder, filepath.Join(folder, "gone.png")},
		{`\\?\` + folder, filepath.Join(folder, "gone.png")},
		{`\??\` + folder, filepath.Join(folder, "gone.png")},
		{`\\.\` + folder, filepath.Join(folder, "gone.png")},
		{folder, filepath.Join(`\\.\`+folder, "gone.png")},
		{folder, filepath.Join(folder, "gone.png ")},
		{folder, `//?/` + filepath.ToSlash(folder) + "/gone.png."},
	} {
		for _, policy := range policies {
			plan := mustPrepare(t, jobRequest(spelling.folder, policy, png(spelling.source)))
			if policy == CollisionSkip {
				assertItems(t, plan, []expect{{"gone.png", ActionSkip, ReasonSource}})
				continue
			}
			assertItems(t, plan, []expect{{"gone_2.png", ActionCreate, ReasonSource}})
		}
	}
	for _, protected := range []string{`//?/` + filepath.ToSlash(folder) + "/gone.png.", `\\?/` + folder + `\gone.png .`} {
		request := jobRequest(folder, CollisionRename, png(filepath.Join(t.TempDir(), "gone.png")))
		request.Protected = []string{protected}
		assertItems(t, mustPrepare(t, request), []expect{{"gone_2.png", ActionCreate, ReasonSource}})
	}
}

// TestPrepareAcceptsProtectedFoldersAndRoots: the source list holds a dropped
// folder or drive root it cannot read as an inaccessible item, which the job
// passes on as a protected path. Such a path is only compared, so it does not
// fail the job. A folder or root whose identity can be read is no file a
// destination can be, so a confirmed Overwrite still replaces, and so is a
// root that cannot be reached, such as a drive with no medium.
func TestPrepareAcceptsProtectedFoldersAndRoots(t *testing.T) {
	in := t.TempDir()
	root := filepath.VolumeName(in) + string(filepath.Separator)
	overwrite := func(t *testing.T, protected string) Plan {
		t.Helper()
		out := t.TempDir()
		writeFile(t, filepath.Join(out, "x.png"), "earlier")
		request := jobRequest(out, CollisionOverwrite, png(filepath.Join(in, "x.png")))
		request.Protected = []string{protected}
		return mustPrepare(t, request)
	}
	for _, protected := range []string{root, in, filepath.Join(in, ".."), in + string(filepath.Separator) + "."} {
		assertItems(t, overwrite(t, protected), []expect{{"x.png", ActionReplace, ReasonNone}})
	}
	// A root names a folder however it is reached, so one that cannot be
	// reached is no file an existing destination may be.
	if drive, ok := missingDrive(t); ok {
		assertItems(t, overwrite(t, drive), []expect{{"x.png", ActionReplace, ReasonNone}})
	}
}

// TestPrepareKeepsNaturalNamesAheadOfNumberedOnes: a source whose own name
// is free keeps it, even when an earlier source's numbered name would have
// taken it.
func TestPrepareKeepsNaturalNamesAheadOfNumberedOnes(t *testing.T) {
	plan := mustPrepare(t, jobRequest(t.TempDir(), CollisionRename,
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "x_2.png")),
	))
	assertItems(t, plan, []expect{
		{"x.png", ActionCreate, ReasonNone},
		{"x_3.png", ActionCreate, ReasonDuplicate},
		{"x_2.png", ActionCreate, ReasonNone},
	})
}

// TestPrepareNumberedNamesAvoidSourcesAndClaims: a numbered name is never
// a source or another item's destination, and Rename and Overwrite alike
// pass over an existing file with a numbered name.
func TestPrepareNumberedNamesAvoidSourcesAndClaims(t *testing.T) {
	want := []expect{
		{"x.png", ActionCreate, ReasonNone},
		{"x_4.png", ActionCreate, ReasonDuplicate},
		{"x_2_2.png", ActionCreate, ReasonSource},
	}
	for _, policy := range []Collision{CollisionRename, CollisionOverwrite} {
		out := t.TempDir()
		resident := filepath.Join(out, "x_2.png")
		writeFile(t, resident, "a source inside the output folder")
		writeFile(t, filepath.Join(out, "x_3.png"), "an earlier result")
		plan := mustPrepare(t, jobRequest(out, policy,
			png(filepath.Join(t.TempDir(), "x.png")),
			png(filepath.Join(t.TempDir(), "x.png")),
			png(resident),
		))
		assertItems(t, plan, want)
		if !plan.Items[1].Renamed() {
			t.Fatalf("%s: a duplicate under a numbered name does not report Renamed", policy)
		}
	}
}

// TestPrepareOverwriteNeverReplacesNumberedNames pins RSZ-020, RSZ-026, and
// AC-R10 for renamed results: a confirmed Overwrite replaces only a
// result's natural destination. A file with a numbered name, such as a
// photo_2.png the job does not list beside the photo.png it resizes into
// its own folder, may be the user's original, so a renamed result takes the
// first unused name instead.
func TestPrepareOverwriteNeverReplacesNumberedNames(t *testing.T) {
	t.Run("source folder", func(t *testing.T) {
		folder := t.TempDir()
		source := filepath.Join(folder, "photo.png")
		original := filepath.Join(folder, "photo_2.png")
		writeFile(t, source, "listed original")
		writeFile(t, original, "unlisted original")
		plan := mustPrepare(t, jobRequest(folder, CollisionOverwrite, png(source)))
		assertItems(t, plan, []expect{{"photo_3.png", ActionCreate, ReasonSource}})
		materialize(t, plan, "result")
		if readFile(t, source) != "listed original" || readFile(t, original) != "unlisted original" {
			t.Fatal("an original was overwritten")
		}
	})

	t.Run("duplicate", func(t *testing.T) {
		out := t.TempDir()
		original := filepath.Join(out, "x_2.png")
		writeFile(t, filepath.Join(out, "x.png"), "earlier")
		writeFile(t, original, "unlisted original")
		plan := mustPrepare(t, jobRequest(out, CollisionOverwrite,
			png(filepath.Join(t.TempDir(), "x.png")),
			png(filepath.Join(t.TempDir(), "x.png")),
		))
		assertItems(t, plan, []expect{
			{"x.png", ActionReplace, ReasonNone},
			{"x_3.png", ActionCreate, ReasonDuplicate},
		})
		materialize(t, plan, "result")
		if readFile(t, original) != "unlisted original" {
			t.Fatal("a file with a numbered name was overwritten")
		}
	})
}

// TestPrepareRepeatedRuns pins RSZ-049: a re-run plans against the results
// the earlier run left, never assuming them. Rename adds new numbered
// results, Skip skips, and Overwrite replaces the results with natural names
// and adds a new numbered result for a duplicate, since a file with a
// numbered name may as well be an original as an earlier result.
func TestPrepareRepeatedRuns(t *testing.T) {
	sources := []Source{
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "x.png")),
		png(filepath.Join(t.TempDir(), "y.png")),
	}
	want := map[Collision][]expect{
		CollisionRename: {
			{"x_3.png", ActionCreate, ReasonExists},
			{"x_4.png", ActionCreate, ReasonExists},
			{"y_2.png", ActionCreate, ReasonExists},
		},
		CollisionSkip: {
			{"x.png", ActionSkip, ReasonExists},
			{"x.png", ActionSkip, ReasonExists},
			{"y.png", ActionSkip, ReasonExists},
		},
		CollisionOverwrite: {
			{"x.png", ActionReplace, ReasonNone},
			{"x_3.png", ActionCreate, ReasonDuplicate},
			{"y.png", ActionReplace, ReasonNone},
		},
	}
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			out := t.TempDir()
			first := mustPrepare(t, jobRequest(out, CollisionRename, sources...))
			assertItems(t, first, []expect{
				{"x.png", ActionCreate, ReasonNone},
				{"x_2.png", ActionCreate, ReasonDuplicate},
				{"y.png", ActionCreate, ReasonNone},
			})
			materialize(t, first, "first")

			second := mustPrepare(t, jobRequest(out, policy, sources...))
			assertItems(t, second, want[policy])
			materialize(t, second, "second")
			for index, item := range first.Items {
				replaced := false
				for _, later := range second.Items {
					if later.Action == ActionReplace && later.Destination == item.Destination {
						replaced = true
					}
				}
				wantContent := fmt.Sprintf("first result %d", index)
				if got := readFile(t, item.Destination); !replaced && got != wantContent {
					t.Fatalf("earlier result %s = %q, want it untouched", item.Destination, got)
				}
			}
			if policy != CollisionOverwrite {
				return
			}
			third := mustPrepare(t, jobRequest(out, policy, sources...))
			assertItems(t, third, []expect{
				{"x.png", ActionReplace, ReasonNone},
				{"x_4.png", ActionCreate, ReasonDuplicate},
				{"y.png", ActionReplace, ReasonNone},
			})
			if got := readFile(t, first.Items[1].Destination); got != "first result 1" {
				t.Fatalf("the first run's numbered result = %q, want it untouched", got)
			}
		})
	}
}

// TestPrepareSkipsIdentityUnlessOverwriting: Rename and Skip never replace
// a file, so they plan without reading any file identity.
func TestPrepareSkipsIdentityUnlessOverwriting(t *testing.T) {
	out := t.TempDir()
	writeFile(t, filepath.Join(out, "x.png"), "earlier")
	writeFile(t, filepath.Join(out, "x_2.png"), "earlier")
	in := t.TempDir()
	sources := []Source{png(filepath.Join(in, "x.png")), png(filepath.Join(in, "y.png"))}
	for _, source := range sources {
		writeFile(t, source.Path, "source")
	}
	for _, policy := range policies {
		calls := 0
		files := faultyFiles{identity: func(path string) (identity, error) {
			calls++
			return identify(path)
		}}
		if _, err := prepare(context.Background(), jobRequest(out, policy, sources...), files); err != nil {
			t.Fatalf("%s: prepare: %v", policy, err)
		}
		if overwrite := policy == CollisionOverwrite; overwrite != (calls > 0) {
			t.Fatalf("%s read %d identities", policy, calls)
		}
	}
}

// TestPrepareFailsOneDestinationWithoutStoppingOthers pins RSZ-044: a
// destination that cannot be checked fails only its own item. A numbered
// name that cannot be checked is passed over, since another one serves.
func TestPrepareFailsOneDestinationWithoutStoppingOthers(t *testing.T) {
	out := t.TempDir()
	writeFile(t, filepath.Join(out, "taken.png"), "earlier")
	denied := map[string]bool{
		PathKey(filepath.Join(out, "bad.png")):     true,
		PathKey(filepath.Join(out, "taken_2.png")): true,
	}
	files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
		if denied[PathKey(path)] {
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
		}
		return os.Lstat(path)
	}}
	sources := []Source{
		png(filepath.Join(t.TempDir(), "good.png")),
		png(filepath.Join(t.TempDir(), "bad.png")),
		png(filepath.Join(t.TempDir(), "taken.png")),
		png(filepath.Join(t.TempDir(), "after.png")),
	}
	want := map[Collision][]expect{
		CollisionRename: {
			{"good.png", ActionCreate, ReasonNone},
			{"bad.png", ActionFail, ReasonNone},
			{"taken_3.png", ActionCreate, ReasonExists},
			{"after.png", ActionCreate, ReasonNone},
		},
		CollisionSkip: {
			{"good.png", ActionCreate, ReasonNone},
			{"bad.png", ActionFail, ReasonNone},
			{"taken.png", ActionSkip, ReasonExists},
			{"after.png", ActionCreate, ReasonNone},
		},
		CollisionOverwrite: {
			{"good.png", ActionCreate, ReasonNone},
			{"bad.png", ActionFail, ReasonNone},
			{"taken.png", ActionReplace, ReasonNone},
			{"after.png", ActionCreate, ReasonNone},
		},
	}
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			plan, err := prepare(context.Background(), jobRequest(out, policy, sources...), files)
			if err != nil {
				t.Fatalf("prepare: %v", err)
			}
			assertItems(t, plan, want[policy])
			for _, item := range plan.Items {
				if item.Action != ActionFail {
					continue
				}
				assertKind(t, item.Err, KindDestination)
				if !errors.Is(item.Err, fs.ErrPermission) {
					t.Fatalf("item error = %v, want the permission failure", item.Err)
				}
			}
		})
	}

	// Once the output folder itself cannot be reached, the search stops at
	// the first name it cannot check rather than trying every other, and
	// the job fails with the folder's failure, which is what stopped it,
	// not the failure of the name it passed over (UX-010).
	t.Run("folder gone", func(t *testing.T) {
		gone := false
		calls := 0
		files := faultyFiles{
			lstat: func(path string) (fs.FileInfo, error) {
				calls++
				if denied[PathKey(path)] {
					gone = true
					return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
				}
				return os.Lstat(path)
			},
			stat: func(path string) (fs.FileInfo, error) {
				if gone {
					return nil, &fs.PathError{Op: "stat", Path: path, Err: windows.ERROR_PATH_NOT_FOUND}
				}
				return os.Stat(path)
			},
		}
		_, err := prepare(context.Background(), jobRequest(out, CollisionRename, sources[2]), files)
		failure := assertKind(t, err, KindFolder)
		if !errors.Is(failure, windows.ERROR_PATH_NOT_FOUND) || errors.Is(failure, fs.ErrPermission) ||
			failure.Op != "open output folder" || calls != 2 {
			t.Fatalf("error = %v after %d checks, want the folder's failure after 2", failure, calls)
		}
	})
}

// TestPrepareFailsWhenTheFolderGoes: a name is free only when it is missing
// from a folder that exists. When the output folder goes after Prepare has
// opened it, as when its drive is removed or a file takes its name, no
// destination is planned as
// free, and the job fails once with the folder's failure, as an unusable
// folder does, rather than every item failing on its own (UX-010), whether
// the first name that cannot be checked is a natural destination or a
// numbered one.
func TestPrepareFailsWhenTheFolderGoes(t *testing.T) {
	for _, policy := range policies {
		t.Run(string(policy), func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			lstats := 0
			files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
				lstats++
				if err := os.Remove(out); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("remove the output folder: %v", err)
				}
				return os.Lstat(path)
			}}
			// The first source lies in the output folder, so its result
			// needs a numbered name; the others need their natural names.
			sources := []Source{png(filepath.Join(out, "x.png"))}
			for index := 0; index < 50; index++ {
				sources = append(sources, png(filepath.Join(t.TempDir(), fmt.Sprintf("y%d.png", index))))
			}
			_, err := prepare(context.Background(), jobRequest(out, policy, sources...), files)
			failure := assertKind(t, err, KindFolder)
			if !errors.Is(failure, fs.ErrNotExist) || failure.Op != "open output folder" {
				t.Fatalf("error = %v, want the missing folder", failure)
			}
			if lstats != 1 {
				t.Fatalf("checked %d destinations, want only the first", lstats)
			}
		})
	}

	// A Rename search that meets the folder gone fails the job the same way.
	t.Run("numbered name", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out")
		files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
			if strings.EqualFold(filepath.Base(path), "x_2.png") {
				if err := os.Remove(out); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("remove the output folder: %v", err)
				}
			}
			return os.Lstat(path)
		}}
		_, err := prepare(context.Background(), jobRequest(out, CollisionRename, png(filepath.Join(out, "x.png"))), files)
		if failure := assertKind(t, err, KindFolder); !errors.Is(failure, fs.ErrNotExist) {
			t.Fatalf("error = %v, want the missing folder", failure)
		}
	})

	// A file that takes the output folder's name after Prepare opened it
	// leaves the folder's path reachable, but no name in it can be checked,
	// as Windows reports ERROR_PATH_NOT_FOUND for them. The job fails once
	// with ErrNotFolder, as it does when the file is there before Prepare
	// runs, rather than every item failing on its own.
	for _, policy := range policies {
		t.Run(string(policy)+" replaced by a file", func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			lstats := 0
			files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
				lstats++
				if lstats == 1 {
					if err := os.Remove(out); err != nil {
						t.Fatalf("remove the output folder: %v", err)
					}
					writeFile(t, out, "file")
				}
				return os.Lstat(path)
			}}
			var sources []Source
			for index := 0; index < 20; index++ {
				sources = append(sources, png(filepath.Join(t.TempDir(), fmt.Sprintf("y%d.png", index))))
			}
			_, err := prepare(context.Background(), jobRequest(out, policy, sources...), files)
			failure := assertKind(t, err, KindFolder)
			if !errors.Is(failure, ErrNotFolder) || failure.Op != "open output folder" {
				t.Fatalf("error = %v, want ErrNotFolder", failure)
			}
			if lstats != 1 {
				t.Fatalf("checked %d destinations, want only the first", lstats)
			}
			if readFile(t, out) != "file" {
				t.Fatal("the file in the folder's place was changed")
			}
		})
	}
}

// TestPrepareChecksTheFolderSparingly: destinations that cannot be checked
// in a folder that stays reachable fail only their own items, and the
// folder is checked at the first, second, fourth, and so on of them, not at
// every one.
func TestPrepareChecksTheFolderSparingly(t *testing.T) {
	out := t.TempDir()
	stats := 0
	files := faultyFiles{
		lstat: func(path string) (fs.FileInfo, error) {
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
		},
		stat: func(path string) (fs.FileInfo, error) {
			stats++
			return os.Stat(path)
		},
	}
	var sources []Source
	for index := 0; index < 100; index++ {
		sources = append(sources, png(filepath.Join(t.TempDir(), fmt.Sprintf("x%d.png", index))))
	}
	plan, err := prepare(context.Background(), jobRequest(out, CollisionRename, sources...), files)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	for index, item := range plan.Items {
		if item.Action != ActionFail || !errors.Is(item.Err, fs.ErrPermission) {
			t.Fatalf("item %d = %v (%v), want the permission failure", index, item.Action, item.Err)
		}
	}
	// One check when Prepare opens the folder, then at 1, 2, 4, ..., 64.
	if stats != 1+7 {
		t.Fatalf("checked the folder %d times, want %d", stats, 1+7)
	}
}

// TestPrepareSearchesPastUncheckableNames: a search passing over names it
// cannot check, in a folder that stays reachable, checks the folder at the
// first, second, fourth, and so on such name rather than at every one, and
// each item whose search for the name finds none says why (UX-010), not
// only the first.
func TestPrepareSearchesPastUncheckableNames(t *testing.T) {
	out := t.TempDir()
	natural := PathKey(filepath.Join(out, "x.png"))
	lstats, stats := 0, 0
	files := faultyFiles{
		lstat: func(path string) (fs.FileInfo, error) {
			lstats++
			if PathKey(path) == natural {
				return fakeInfo{name: filepath.Base(path)}, nil
			}
			return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
		},
		stat: func(path string) (fs.FileInfo, error) {
			stats++
			return os.Stat(path)
		},
	}
	plan, err := prepare(context.Background(), jobRequest(out, CollisionRename,
		png(filepath.Join(t.TempDir(), "x.png")), png(filepath.Join(t.TempDir(), "X.png"))), files)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	assertItems(t, plan, []expect{{"x.png", ActionFail, ReasonExists}, {"X.png", ActionFail, ReasonExists}})
	for index, item := range plan.Items {
		if !errors.Is(item.Err, ErrNoUnusedName) || !errors.Is(item.Err, fs.ErrPermission) {
			t.Fatalf("item %d error = %v, want ErrNoUnusedName noting the name passed over", index, item.Err)
		}
	}
	// One check of the folder when Prepare opens it, then one at each power
	// of two up to the 9,998 names passed over: 1, 2, 4, ..., 8192.
	if lstats != maxSuffix || stats != 1+14 {
		t.Fatalf("checked %d names and the folder %d times, want %d and %d", lstats, stats, maxSuffix, 1+14)
	}
}

func TestTooLong(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{strings.Repeat("a", 255), false},
		{strings.Repeat("a", 256), true},
		{strings.Repeat("é", 255), false}, // 510 bytes, 255 code units
		{strings.Repeat("é", 256), true},
		{strings.Repeat("😀", 127) + "a", false}, // two code units each
		{strings.Repeat("😀", 128), true},
		// Go holds an unpaired surrogate, which an NTFS name may contain, in
		// three bytes of WTF-8; Windows stores it as one code unit.
		{strings.Repeat("a", 252) + strings.Repeat("\xed\xa0\x80", 3), false},
		{strings.Repeat("a", 253) + strings.Repeat("\xed\xa0\x80", 3), true},
		{strings.Repeat("é", 254) + "\xff", false}, // a stray byte arrives as U+FFFD
		{strings.Repeat("é", 255) + "\xff", true},
		{strings.Repeat("�", 255), false},
	}
	for _, test := range tests {
		if got := tooLong(test.name); got != test.want {
			t.Errorf("tooLong(%d bytes) = %v, want %v", len(test.name), got, test.want)
		}
		// Each case agrees with the name Windows would receive.
		encoded, err := windows.UTF16FromString(test.name)
		if err != nil {
			t.Fatalf("encode %q: %v", test.name, err)
		}
		if units := len(encoded) - 1; (units > maxNameLength) != test.want {
			t.Errorf("a %d-byte name is %d code units, so want %v is wrong", len(test.name), units, test.want)
		}
	}
}

// TestPrepareRejectsNamesTooLongForWindows: a name Windows would refuse,
// natural or numbered, fails its item with an explanation that names it,
// while the item's Destination stays its natural destination.
func TestPrepareRejectsNamesTooLongForWindows(t *testing.T) {
	out := t.TempDir()
	fits := strings.Repeat("a", 251)        // 255 with .png
	tooLongName := strings.Repeat("b", 252) // 256 with .png
	writeFile(t, filepath.Join(out, fits+".png"), "earlier")
	plan := mustPrepare(t, jobRequest(out, CollisionRename,
		png(filepath.Join(t.TempDir(), fits+".png")),
		png(filepath.Join(t.TempDir(), tooLongName+".png")),
		jpeg(filepath.Join(t.TempDir(), tooLongName[:251]+".jpeg")),
	))
	assertItems(t, plan, []expect{
		{fits + ".png", ActionFail, ReasonExists},
		{tooLongName + ".png", ActionFail, ReasonNone},
		{tooLongName[:251] + ".jpg", ActionCreate, ReasonNone},
	})
	for index, name := range []string{fits + "_2.png", tooLongName + ".png"} {
		item := plan.Items[index]
		assertKind(t, item.Err, KindDestination)
		if !errors.Is(item.Err, ErrNameTooLong) || !strings.Contains(item.Err.Error(), name) {
			t.Fatalf("item %d error = %v, want ErrNameTooLong naming %s", index, item.Err, name)
		}
	}
}

// TestPrepareBoundsTheRenameSearch: a folder where every name is taken
// fails the item instead of searching forever, and a later item with the
// same name fails without searching again.
func TestPrepareBoundsTheRenameSearch(t *testing.T) {
	out := t.TempDir()
	calls := 0
	files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
		calls++
		return fakeInfo{name: filepath.Base(path)}, nil
	}}
	plan, err := prepare(context.Background(), jobRequest(out, CollisionRename,
		png(filepath.Join(t.TempDir(), "x.png")), png(filepath.Join(t.TempDir(), "X.png"))), files)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	assertItems(t, plan, []expect{{"x.png", ActionFail, ReasonExists}, {"X.png", ActionFail, ReasonExists}})
	for _, item := range plan.Items {
		if !errors.Is(item.Err, ErrNoUnusedName) {
			t.Fatalf("item error = %v, want ErrNoUnusedName", item.Err)
		}
	}
	if calls != maxSuffix {
		t.Fatalf("checked %d names, want %d", calls, maxSuffix)
	}
}

// TestPrepareRenameSearchIsLinear: many sources with one name each take the
// next numbered name without walking past every name already given out, so
// planning a large job of same-named files stays fast.
func TestPrepareRenameSearchIsLinear(t *testing.T) {
	const count = 2000
	in := t.TempDir()
	sources := make([]Source, count)
	for index := range sources {
		sources[index] = png(filepath.Join(in, fmt.Sprint(index), "icon.png"))
	}
	files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: windows.ERROR_FILE_NOT_FOUND}
	}}
	request := jobRequest(t.TempDir(), CollisionRename, sources...)
	var plan Plan
	allocations := testing.AllocsPerRun(1, func() {
		var err error
		if plan, err = prepare(context.Background(), request, files); err != nil {
			t.Fatalf("prepare: %v", err)
		}
	})
	for index, item := range plan.Items {
		want := "icon.png"
		if index > 0 {
			want = fmt.Sprintf("icon_%d.png", index+1)
		}
		if filepath.Base(item.Destination) != want || item.Action != ActionCreate {
			t.Fatalf("item %d = %v %s, want create %s", index, item.Action, item.Destination, want)
		}
	}
	if allocations > 100*count {
		t.Fatalf("planning %d same-named sources made %.0f allocations, want at most %d", count, allocations, 100*count)
	}
}

func TestPrepareObservesCancellation(t *testing.T) {
	sources := []Source{png(filepath.Join(t.TempDir(), "x.png")), png(filepath.Join(t.TempDir(), "y.png"))}

	t.Run("before", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := Prepare(ctx, jobRequest(out, CollisionRename, sources...))
		assertKind(t, err, KindCanceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if _, statErr := os.Stat(out); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("a cancelled job created the output folder: %v", statErr)
		}
	})

	t.Run("between items", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
			cancel()
			return os.Lstat(path)
		}}
		_, err := prepare(ctx, jobRequest(t.TempDir(), CollisionRename, sources...), files)
		assertKind(t, err, KindCanceled)
	})

	t.Run("during the rename search", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		files := faultyFiles{lstat: func(path string) (fs.FileInfo, error) {
			calls++
			if calls == 5 {
				cancel()
			}
			return fakeInfo{name: filepath.Base(path)}, nil
		}}
		_, err := prepare(ctx, jobRequest(t.TempDir(), CollisionRename, sources[0]), files)
		assertKind(t, err, KindCanceled)
		if calls != 5 {
			t.Fatalf("checked %d names after cancellation at 5", calls)
		}
	})
}

// TestPrepareNeverOverwritesASource generates many random jobs — sources
// spread over two input folders and the output folder itself, listed files
// the job does not process, earlier results, folders, and hard links to
// sources occupying destinations — and checks the plan of each against the
// collision rules, then writes every planned result and checks that no
// listed file changed (RSZ-024 to RSZ-026, NFR-020).
func TestPrepareNeverOverwritesASource(t *testing.T) {
	stems := []string{"a", "A", "b", "a_2", "B_2", "a_3"}
	extensions := []string{".png", ".PNG", ".jpg", ".jpeg"}
	formats := []Format{FormatKeepSource, FormatPNG, FormatJPEG}
	numbered := regexp.MustCompile(`^(.*)_([0-9]+)(\.png|\.jpg)$`)
	random := rand.New(rand.NewSource(5))
	for scenario := 0; scenario < 120; scenario++ {
		base := t.TempDir()
		folders := []string{filepath.Join(base, "in1"), filepath.Join(base, "in2"), filepath.Join(base, "out")}
		out := folders[2]
		var sources []Source
		var protected []string
		var listed []string
		seen := map[string]bool{}
		sourceCount, protectedCount := 1+random.Intn(6), random.Intn(3)
		for len(sources) < sourceCount || len(protected) < protectedCount {
			name := stems[random.Intn(len(stems))] + extensions[random.Intn(len(extensions))]
			path := filepath.Join(folders[random.Intn(len(folders))], name)
			if seen[PathKey(path)] {
				continue
			}
			seen[PathKey(path)] = true
			writeFile(t, path, "listed "+path)
			listed = append(listed, path)
			if len(sources) == sourceCount {
				protected = append(protected, path)
				continue
			}
			format := decode.FormatPNG
			if random.Intn(2) == 0 {
				format = decode.FormatJPEG
			}
			sources = append(sources, Source{Path: path, Format: format})
		}
		if err := os.MkdirAll(out, 0o755); err != nil {
			t.Fatalf("create output folder: %v", err)
		}
		for extra := random.Intn(5); extra > 0; extra-- {
			name := stems[random.Intn(len(stems))] + []string{".png", ".jpg"}[random.Intn(2)]
			path := filepath.Join(out, name)
			if _, err := os.Lstat(path); err == nil {
				continue
			}
			switch random.Intn(3) {
			case 0:
				writeFile(t, path, "earlier result")
			case 1:
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatalf("create folder %s: %v", path, err)
				}
			case 2:
				target := listed[random.Intn(len(listed))]
				if err := os.Link(target, path); err != nil {
					t.Fatalf("hard-link %s to %s: %v", path, target, err)
				}
			}
		}
		policy := policies[random.Intn(len(policies))]
		request := jobRequest(out, policy, sources...)
		request.Protected = protected
		request.Format = formats[random.Intn(len(formats))]
		label := fmt.Sprintf("scenario %d (%s, %s)", scenario, policy, request.Format)

		existed := map[string]fs.FileInfo{}
		entries, err := os.ReadDir(out)
		if err != nil {
			t.Fatalf("%s: list output folder: %v", label, err)
		}
		for _, entry := range entries {
			info, err := os.Lstat(filepath.Join(out, entry.Name()))
			if err != nil {
				t.Fatalf("%s: inspect %s: %v", label, entry.Name(), err)
			}
			existed[strings.ToUpper(entry.Name())] = info
		}
		listedInfos := make([]fs.FileInfo, len(listed))
		listedKeys := map[string]bool{}
		for index, path := range listed {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("%s: inspect listed file: %v", label, err)
			}
			listedInfos[index] = info
			listedKeys[PathKey(path)] = true
		}

		plan := mustPrepare(t, request)
		written := map[string]bool{}
		for index, item := range plan.Items {
			source := sources[index]
			natural := stem(resolvedPath(source.Path)) + Extension(EncodedFormat(request.Format, source.Format))
			name := filepath.Base(item.Destination)
			if filepath.Dir(item.Destination) != out {
				t.Fatalf("%s: item %d destination %s is outside the output folder", label, index, item.Destination)
			}
			if item.Reason == ReasonDuplicate && (item.DuplicateOf < 0 || item.DuplicateOf >= index) ||
				item.Reason != ReasonDuplicate && item.DuplicateOf != -1 {
				t.Fatalf("%s: item %d for %v is a duplicate of item %d", label, index, item.Reason, item.DuplicateOf)
			}
			switch item.Action {
			case ActionFail:
				t.Fatalf("%s: item %d failed: %v", label, index, item.Err)
			case ActionSkip:
				if policy != CollisionSkip || item.Reason == ReasonNone || item.Reason == ReasonDuplicate || name != natural {
					t.Fatalf("%s: item %d skipped %s for %v", label, index, name, item.Reason)
				}
				continue
			case ActionDefer:
				owner := plan.Items[item.DuplicateOf]
				if policy != CollisionSkip || item.Reason != ReasonDuplicate || name != natural ||
					owner.Action != ActionCreate || PathKey(owner.Destination) != PathKey(item.Destination) {
					t.Fatalf("%s: item %d defers %s to item %d", label, index, name, item.DuplicateOf)
				}
				continue
			case ActionReplace:
				// Only a natural destination is ever replaced: a file with
				// a numbered name may be an original nobody listed.
				info, ok := existed[strings.ToUpper(name)]
				if policy != CollisionOverwrite || item.Reason != ReasonNone || !ok || !info.Mode().IsRegular() {
					t.Fatalf("%s: item %d replaces %s, which it must not", label, index, name)
				}
			case ActionCreate:
				if _, ok := existed[strings.ToUpper(name)]; ok {
					t.Fatalf("%s: item %d creates %s, which already exists", label, index, name)
				}
			}
			if item.Reason == ReasonNone {
				if name != natural {
					t.Fatalf("%s: item %d writes %s, not its natural %s", label, index, name, natural)
				}
			} else if match := numbered.FindStringSubmatch(name); match == nil ||
				match[1]+match[3] != natural || match[2] == "0" || match[2] == "1" || strings.HasPrefix(match[2], "0") {
				t.Fatalf("%s: renamed item %d writes %s, not a numbered %s", label, index, name, natural)
			}
			key := PathKey(item.Destination)
			if listedKeys[key] {
				t.Fatalf("%s: item %d writes the listed path %s", label, index, item.Destination)
			}
			if written[key] {
				t.Fatalf("%s: two items write %s", label, item.Destination)
			}
			written[key] = true
			if info, ok := existed[strings.ToUpper(name)]; ok {
				for _, listedInfo := range listedInfos {
					if os.SameFile(info, listedInfo) {
						t.Fatalf("%s: item %d replaces %s, an alias of a listed file", label, index, name)
					}
				}
			}
		}
		materialize(t, plan, "result")
		for _, path := range listed {
			if got := readFile(t, path); got != "listed "+path {
				t.Fatalf("%s: listed file %s was overwritten with %q", label, path, got)
			}
		}
	}
}

// TestValidateName pins which output names a user may give a source
// (RSZ-031): any name a file may have once its extension follows, of up to
// MaxNameLength UTF-16 code units, DEL included, and none with a character
// Windows forbids in a file name: a control character below 0x20 or one of
// \ / : * ? " < > |.
func TestValidateName(t *testing.T) {
	for _, name := range []string{"hero", "map.tiles", "hero ", " hero", "hero.", "..", "Ünïcode 精灵", "NUL", "a\x7f", strings.Repeat("a", MaxNameLength), strings.Repeat("😀", MaxNameLength/2)} {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"a/b", `a\b`, "a:b", "a*", "a?", `a"`, "a<", "a>", "a|b", "a\x00", "a\tb", "a\x1f"} {
		if err := ValidateName(name); !errors.Is(err, ErrNameCharacter) {
			t.Errorf("ValidateName(%q) = %v, want ErrNameCharacter", name, err)
		}
	}
	for _, name := range []string{strings.Repeat("a", MaxNameLength+1), strings.Repeat("😀", MaxNameLength/2+1)} {
		if err := ValidateName(name); !errors.Is(err, ErrNameLength) {
			t.Errorf("ValidateName(%d bytes) = %v, want ErrNameLength", len(name), err)
		}
	}
	if err := ValidateName(""); err == nil {
		t.Error("ValidateName accepted an empty name")
	}
}

// TestPrepareUsesTheOutputNameGiven pins RSZ-031 in the plan: a source given
// an output name is planned under that name with the extension of its
// encoded format, whatever its own name, and the policies apply to the name
// as to a source's own: two sources whose names meet, given or their own,
// are told apart in request order, the later numbered under Rename, and an
// existing file keeps its name. A source given no name keeps its own, and a
// name given is never planned onto a listed source. A request whose name ValidateName
// refuses is refused whole.
func TestPrepareUsesTheOutputNameGiven(t *testing.T) {
	in := t.TempDir()
	named := func(source Source, name string) Source {
		source.Name = name
		return source
	}
	out := filepath.Join(t.TempDir(), "out")
	writeFile(t, filepath.Join(out, "taken.png"), "existing")
	sources := []Source{
		named(jpeg(filepath.Join(in, "photo.jpg")), "hero"),
		named(png(filepath.Join(in, "a.png")), "sprite"),
		named(png(filepath.Join(in, "b.png")), "sprite"),
		png(filepath.Join(in, "hero.png")),
		named(png(filepath.Join(in, "c.png")), "taken"),
		named(png(filepath.Join(in, "d.png")), "photo"),
	}
	request := jobRequest(out, CollisionRename, sources...)
	request.Format = FormatPNG
	plan := mustPrepare(t, request)
	assertItems(t, plan, []expect{
		{name: "hero.png", action: ActionCreate, reason: ReasonNone},
		{name: "sprite.png", action: ActionCreate, reason: ReasonNone},
		{name: "sprite_2.png", action: ActionCreate, reason: ReasonDuplicate},
		{name: "hero_2.png", action: ActionCreate, reason: ReasonDuplicate},
		{name: "taken_2.png", action: ActionCreate, reason: ReasonExists},
		{name: "photo.png", action: ActionCreate, reason: ReasonNone},
	})

	// A name given onto a listed source's own path is renamed, as a source's
	// own name would be (RSZ-026).
	request = jobRequest(in, CollisionRename, named(png(filepath.Join(in, "a.png")), "b"), png(filepath.Join(in, "b.png")))
	plan = mustPrepare(t, request)
	if got := filepath.Base(plan.Items[0].Destination); got != "b_2.png" || plan.Items[0].Reason != ReasonSource {
		t.Fatalf("a name given onto a source planned %s for %v, want b_2.png for ReasonSource", got, plan.Items[0].Reason)
	}

	for _, name := range []string{`..\escape`, "a:b"} {
		request = jobRequest(out, CollisionRename, named(png(filepath.Join(in, "a.png")), name))
		if _, err := Prepare(context.Background(), request); !errors.Is(err, ErrNameCharacter) {
			t.Errorf("Prepare with the name %q = %v, want ErrNameCharacter", name, err)
		}
	}
}
