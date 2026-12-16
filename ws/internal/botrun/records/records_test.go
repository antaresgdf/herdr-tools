package records

import (
	"os"
	"path/filepath"
	"testing"

	"herdr-tools/ws/internal/testutil"
)

func TestCleanApply(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"apply-123", "pending"} {
		testutil.WriteFile(t, filepath.Join(dir, name, "MEMORY.md"), "private")
	}
	if err := Clean(dir); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "pending" {
		t.Fatal(entries, err)
	}
}
