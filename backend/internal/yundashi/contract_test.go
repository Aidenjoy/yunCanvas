package yundashi

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContractInactiveByDefault(t *testing.T) {
	t.Setenv(RuntimeConfigEnv, filepath.Join(t.TempDir(), "missing.json"))
	ResetForTest()
	t.Cleanup(ResetForTest)

	if Active() {
		t.Fatalf("expected Active() == false when runtime file is missing")
	}
	if IsUtokenOnly() || HideUpstreamLinks() {
		t.Fatalf("expected boolean flags false when inactive")
	}
	if DataDirName() != "" || RuntimeDirName() != "" || ManagedOrigin() != "" {
		t.Fatalf("expected empty strings when inactive")
	}
}

func TestContractLoadsAndOverridesOrigin(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, RuntimeFileName)
	err := os.WriteFile(cfg, []byte(`{
  "version": 1,
  "env": "dev",
  "productName": "云大师画布",
  "shortName": "云大师画布",
  "appId": "com.yundashi.canvas",
  "protocolScheme": "yundashi-canvas",
  "artifactPrefix": "YundashiCanvas",
  "dataDirName": "YundashiCanvas",
  "runtimeDirName": ".yundashi-canvas",
  "utokenBaseUrl": "http://192.168.110.152:3000/",
  "insecure": true,
  "utokenOnly": true,
  "hideUpstreamLinks": true,
  "updateFeedUrl": null
}`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(RuntimeConfigEnv, cfg)
	ResetForTest()
	t.Cleanup(ResetForTest)

	if !Active() {
		t.Fatalf("expected Active() == true")
	}
	if !IsUtokenOnly() || !HideUpstreamLinks() {
		t.Fatalf("expected IsUtokenOnly and HideUpstreamLinks true")
	}
	if got := DataDirName(); got != "YundashiCanvas" {
		t.Fatalf("DataDirName = %q, want YundashiCanvas", got)
	}
	if got := RuntimeDirName(); got != ".yundashi-canvas" {
		t.Fatalf("RuntimeDirName = %q, want .yundashi-canvas", got)
	}
	if got := ManagedOrigin(); got != "http://192.168.110.152:3000" {
		t.Fatalf("ManagedOrigin = %q, want http://192.168.110.152:3000", got)
	}

	SetLoopbackOrigin("http://127.0.0.1:54321/")
	if got := ManagedOrigin(); got != "http://127.0.0.1:54321" {
		t.Fatalf("ManagedOrigin after SetLoopbackOrigin = %q, want http://127.0.0.1:54321", got)
	}
}
