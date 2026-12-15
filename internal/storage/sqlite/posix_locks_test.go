//go:build !windows

package sqlite

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

const lockProbeEnv = "COMPORTA_SQLITE_LOCK_PROBE"

// TestOpenStoreKeepsSQLiteLocks looks at the database from another process, as
// POSIX only reports the locks of others. SQLite holds a shared lock on the
// database and on the shared memory for as long as a WAL connection is open;
// without them the next reader truncates memory the gateway still maps.
func TestOpenStoreKeepsSQLiteLocks(t *testing.T) {
	if dir := os.Getenv(lockProbeEnv); dir != "" {
		probeLocks(t, dir)
		return
	}
	dir := filepath.Join(t.TempDir(), "data")
	s, err := Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	probe := exec.Command(os.Args[0], "-test.run=^TestOpenStoreKeepsSQLiteLocks$") // #nosec G204 -- the test binary itself
	probe.Env = append(os.Environ(), lockProbeEnv+"="+dir)
	if output, err := probe.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
}

func probeLocks(t *testing.T, dir string) {
	// Byte ranges of the SQLite file format: the shared range of the database
	// and the dead man switch of the shared memory.
	for name, span := range map[string]struct{ start, length int64 }{
		"usage.sqlite":     {0x40000000 + 2, 510},
		"usage.sqlite-shm": {128, 1},
	} {
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		lock := unix.Flock_t{Type: unix.F_WRLCK, Whence: 0, Start: span.start, Len: span.length}
		err = unix.FcntlFlock(file.Fd(), unix.F_GETLK, &lock)
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
		if lock.Type == unix.F_UNLCK {
			t.Errorf("the open store holds no lock on %s", name)
		}
	}
}
