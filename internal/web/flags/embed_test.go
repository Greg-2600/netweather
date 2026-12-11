package flags //nolint:testpackage // exercises the unexported asset enumerator

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func TestBuildAvailableKeepsOnlyTopLevelSVGStems(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"gb-eng.svg":    {Data: []byte("<svg/>")},
		"us.svg":        {Data: []byte("<svg/>")},
		"LICENSE.txt":   {Data: []byte("not a flag")},
		"nested/de.svg": {Data: []byte("<svg/>")},
	}

	got := buildAvailable(fsys)
	want := map[string]struct{}{"gb-eng": {}, "us": {}}
	if len(got) != len(want) {
		t.Fatalf("buildAvailable returned %d codes (%v), want %d", len(got), got, len(want))
	}
	for code := range want {
		if _, ok := got[code]; !ok {
			t.Errorf("buildAvailable dropped %q", code)
		}
	}
	for code := range got {
		if _, ok := want[code]; !ok {
			t.Errorf("buildAvailable kept %q, which is not a top-level .svg stem", code)
		}
	}
}

func TestBuildAvailablePanicsWhenRootCannotBeRead(t *testing.T) {
	t.Parallel()

	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("buildAvailable did not panic on an unreadable root")
		}
		if msg := fmt.Sprint(recovered); !strings.Contains(msg, "flags: read embedded assets") {
			t.Fatalf("panic = %q, want the embedded-assets context", msg)
		}
	}()

	buildAvailable(unreadableFS{})
}

// TestAvailableMatchesEmbeddedFiles guards the wiring: the package-level index
// must still come from the embedded SVG set, not from the test filesystem.
func TestAvailableMatchesEmbeddedFiles(t *testing.T) {
	t.Parallel()

	embedded := buildAvailable(files)
	if len(available) != len(embedded) {
		t.Fatalf("available has %d codes, embedded files have %d", len(available), len(embedded))
	}
	for code := range embedded {
		if _, ok := available[code]; !ok {
			t.Errorf("available is missing embedded code %q", code)
		}
	}
	for _, name := range []string{"us", "gb", "xx", "us-ca"} {
		if _, ok := available[name]; !ok {
			t.Errorf("available is missing bundled %q", name)
		}
	}
	if _, ok := available["LICENSE-flag-icons"]; ok {
		t.Error("available indexed the licence text as a flag")
	}
}

type unreadableFS struct{}

func (unreadableFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }
