package yundashi

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeBundleContract(t *testing.T, path, env string) {
	t.Helper()
	payload := `{"version":1,"env":"` + env + `","productName":"Brand","shortName":"Brand",` +
		`"appId":"com.example.brand","protocolScheme":"brand","artifactPrefix":"Brand",` +
		`"dataDirName":"Brand","runtimeDirName":".brand","canvasBaseUrl":"https://token.example.com"}`
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// A macOS bundle keeps the executable in Contents/MacOS and the sidecar contract in Contents/Resources.
func TestCandidatePathsResolveMacOSBundleResources(t *testing.T) {
	t.Setenv(RuntimeConfigEnv, "")

	contents := filepath.Join(t.TempDir(), "Brand.app", "Contents")
	exeDir := filepath.Join(contents, "MacOS")
	resourcesDir := filepath.Join(contents, "Resources")
	contractPath := filepath.Join(resourcesDir, RuntimeFileName)
	writeBundleContract(t, contractPath, "prod")

	candidates := candidatePathsFor(filepath.Join(exeDir, "Brand"))
	if !slices.Contains(candidates, contractPath) {
		t.Fatalf("candidates %v do not include bundle resources contract %s", candidates, contractPath)
	}

	contract, ok := loadContract(candidates)
	if !ok {
		t.Fatalf("loadContract did not pick up %s", contractPath)
	}
	if contract.Env != "prod" || contract.EffectiveBaseURL() != "https://token.example.com" {
		t.Fatalf("unexpected contract: %+v", contract)
	}
}

// The executable-adjacent file is preferred, but an invalid one must not mask the bundle copy.
func TestLoadContractFallsBackFromInvalidExecutableCopy(t *testing.T) {
	t.Setenv(RuntimeConfigEnv, "")

	contents := filepath.Join(t.TempDir(), "Brand.app", "Contents")
	exeDir := filepath.Join(contents, "MacOS")
	resourcesContract := filepath.Join(contents, "Resources", RuntimeFileName)
	writeBundleContract(t, resourcesContract, "dev")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", exeDir, err)
	}
	if err := os.WriteFile(filepath.Join(exeDir, RuntimeFileName), []byte("not json"), 0o644); err != nil {
		t.Fatalf("write invalid contract: %v", err)
	}

	contract, ok := loadContract(candidatePathsFor(filepath.Join(exeDir, "Brand")))
	if !ok || contract.Env != "dev" {
		t.Fatalf("expected bundle resources fallback, got %+v ok=%v", contract, ok)
	}
}

func TestLoadContractWithoutCandidatesIsInactive(t *testing.T) {
	t.Setenv(RuntimeConfigEnv, "")
	if _, ok := loadContract(candidatePathsFor("")); ok {
		t.Fatal("expected inactive contract when no candidate exists")
	}
}
