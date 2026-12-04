package yundashi

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestValidateDarwinDmgPath(t *testing.T) {
	if _, err := ValidateDarwinDmgPath(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := ValidateDarwinDmgPath("/tmp/YundashiCanvas-1.1.0.exe"); err == nil {
		t.Fatal("expected error for .exe on darwin")
	}
	if _, err := ValidateDarwinDmgPath("/tmp/YundashiCanvas-1.1.0.zip"); err == nil {
		t.Fatal("expected error for .zip")
	}
	got, err := ValidateDarwinDmgPath("/tmp/yuncanvas-updates/../yuncanvas-updates/YundashiCanvas 1.1.0.DMG")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Clean("/tmp/yuncanvas-updates/YundashiCanvas 1.1.0.DMG")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveMacAppBundlePath(t *testing.T) {
	cases := []struct {
		exe  string
		want string
	}{
		{"/Applications/YundashiCanvas.app/Contents/MacOS/YundashiCanvas", "/Applications/YundashiCanvas.app"},
		{"/Users/test/My Apps/云大师画布.app/Contents/MacOS/YundashiCanvas", "/Users/test/My Apps/云大师画布.app"},
		{"/usr/local/bin/yuncanvas", ""},
	}
	for _, tc := range cases {
		if got := ResolveMacAppBundlePath(tc.exe); got != tc.want {
			t.Fatalf("ResolveMacAppBundlePath(%q) = %q, want %q", tc.exe, got, tc.want)
		}
	}
}

func TestBuildDarwinOpenArgs(t *testing.T) {
	dmg := "/tmp/yuncanvas-updates/YundashiCanvas (1).dmg"
	if got := BuildDarwinOpenArgs(dmg, false); !reflect.DeepEqual(got, []string{dmg}) {
		t.Fatalf("open args = %v", got)
	}
	if got := BuildDarwinOpenArgs(dmg, true); !reflect.DeepEqual(got, []string{"-R", dmg}) {
		t.Fatalf("reveal fallback args = %v", got)
	}
}

func TestAssertDarwinDmgMagic(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.dmg")
	if err := os.WriteFile(good, buildFakeDMG(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AssertBinaryMagic(good, "darwin"); err != nil {
		t.Fatalf("expected valid dmg, got %v", err)
	}

	bad := filepath.Join(dir, "bad.dmg")
	if err := os.WriteFile(bad, make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AssertBinaryMagic(bad, "darwin"); err == nil {
		t.Fatal("expected koly magic error for invalid dmg")
	}
}
