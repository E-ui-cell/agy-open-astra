package auth

import (
	"os"

	"github.com/AmrUser-48/agy-open/internal/fsutil"
)

// writeFileAtomic persists credential files without ever truncating a good
// copy. The implementation lives in internal/fsutil (temp file in the
// destination directory, fsync, chmod, rename, directory sync); this wrapper
// pins the credential directory mode to 0700.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	return fsutil.WriteFileAtomic(path, data, perm, 0700)
}
