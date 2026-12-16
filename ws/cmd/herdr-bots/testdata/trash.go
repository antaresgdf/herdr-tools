package trash

import (
	"context"
	"os"
	"path/filepath"
)

func Move(_ context.Context, path string) error {
	return os.Rename(path, filepath.Join(os.Getenv("HOME"), "trashed-"+filepath.Base(path)))
}
