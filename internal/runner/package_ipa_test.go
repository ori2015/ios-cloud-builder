package runner

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The signing job reads the package with extractUnsignedIPA, so that is what has to return the same application.
func TestPackageExtractedIPARoundTrip(t *testing.T) {
	t.Parallel()
	app := filepath.Join(t.TempDir(), "Payload", "App.app")
	files := map[string]struct {
		data string
		mode os.FileMode
	}{
		"App":        {"Mach-O fixture", 0755},
		"Info.plist": {"plist", 0644},
		"he.lproj/\u05e9\u05dc\u05d5\u05dd.strings": {"text", 0644},
		"Frameworks/Kit.framework/Kit":              {"library", 0755},
		"empty.dat":                                 {"", 0644},
	}
	for name, file := range files {
		path := filepath.Join(app, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.data), file.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(app, "EmptyFolder"), 0755); err != nil {
		t.Fatal(err)
	}
	ipa := filepath.Join(t.TempDir(), "App.ipa")
	if err := packageExtractedIPA(executor{}, app, ipa); err != nil {
		t.Fatal(err)
	}
	extracted, err := extractUnsignedIPA(ipa, filepath.Join(t.TempDir(), "copy"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(extracted) != "App.app" {
		t.Fatalf("application = %q", extracted)
	}
	count := 0
	if err := filepath.WalkDir(extracted, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr == nil && !entry.IsDir() {
			count++
		}
		return walkErr
	}); err != nil {
		t.Fatal(err)
	}
	if count != len(files) {
		t.Fatalf("extracted %d files, want %d", count, len(files))
	}
	for name, file := range files {
		path := filepath.Join(extracted, filepath.FromSlash(name))
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, []byte(file.data)) {
			t.Errorf("%s = %q, %v", name, data, err)
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0111 != file.mode&0111 {
			t.Errorf("%s mode = %v, want %v", name, info.Mode().Perm(), file.mode)
		}
	}
	if info, err := os.Stat(filepath.Join(extracted, "EmptyFolder")); err != nil || !info.IsDir() {
		t.Errorf("empty folder was lost: %v", err)
	}
}

func TestPackageExtractedIPARefusesLinks(t *testing.T) {
	t.Parallel()
	app := filepath.Join(t.TempDir(), "App.app")
	if err := os.Mkdir(app, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(app, "link")); err != nil {
		t.Skip("links are not available here")
	}
	ipa := filepath.Join(t.TempDir(), "App.ipa")
	if err := packageExtractedIPA(executor{}, app, ipa); err == nil {
		t.Fatal("an application with a link was packaged")
	}
	if _, err := os.Lstat(ipa); !os.IsNotExist(err) {
		t.Fatal("a refused package was left on disk")
	}
}
