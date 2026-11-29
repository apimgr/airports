package backup

import (
	"os"
	"testing"

	"github.com/apimgr/airports/src/paths"
)

// testTempDir creates a private directory in the project-scoped OS temp tree.
func testTempDir(t *testing.T) string {
	t.Helper()
	dir, err := paths.CreateTempDir()
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove test temp directory: %v", err)
		}
	})
	return dir
}
