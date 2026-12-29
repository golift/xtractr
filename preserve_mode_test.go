package xtractr_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cavaliergopher/cpio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golift.io/xtractr"
)

// modeEntry is one archive member. A name that ends in a slash is a folder.
type modeEntry struct {
	name string
	mode os.FileMode
}

func (e modeEntry) isDir() bool { return strings.HasSuffix(e.name, "/") }

func (e modeEntry) body() []byte {
	if e.isDir() {
		return nil
	}

	return []byte(e.name)
}

func modeTar(t *testing.T, entries []modeEntry) []byte {
	t.Helper()

	var buf bytes.Buffer

	writer := tar.NewWriter(&buf)

	for _, entry := range entries {
		header := &tar.Header{
			Name: entry.name, Mode: int64(entry.mode), Size: int64(len(entry.body())), Typeflag: tar.TypeReg,
		}
		if entry.isDir() {
			header.Typeflag = tar.TypeDir
		}

		require.NoError(t, writer.WriteHeader(header))
		_, err := writer.Write(entry.body())
		require.NoError(t, err)
	}

	require.NoError(t, writer.Close())

	return buf.Bytes()
}

func modeZip(t *testing.T, entries []modeEntry) []byte {
	t.Helper()

	var buf bytes.Buffer

	writer := zip.NewWriter(&buf)

	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name}
		if entry.isDir() {
			header.SetMode(entry.mode | os.ModeDir)
		} else {
			header.SetMode(entry.mode)
		}

		file, err := writer.CreateHeader(header)
		require.NoError(t, err)
		_, err = file.Write(entry.body())
		require.NoError(t, err)
	}

	require.NoError(t, writer.Close())

	return buf.Bytes()
}

func modeCPIO(t *testing.T, entries []modeEntry) []byte {
	t.Helper()

	var buf bytes.Buffer

	writer := cpio.NewWriter(&buf)

	for _, entry := range entries {
		kind := cpio.FileMode(cpio.TypeReg)
		if entry.isDir() {
			kind = cpio.TypeDir
		}

		require.NoError(t, writer.WriteHeader(&cpio.Header{
			Name: strings.TrimSuffix(entry.name, "/"),
			Mode: kind | cpio.FileMode(entry.mode),
			Size: int64(len(entry.body())),
		}))

		_, err := writer.Write(entry.body())
		require.NoError(t, err)
	}

	require.NoError(t, writer.Close())

	return buf.Bytes()
}

// modeExtract writes the archive beside out and extracts it.
func modeExtract(t *testing.T, name string, archive []byte, xFile *xtractr.XFile) {
	t.Helper()

	xFile.FilePath = filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(xFile.FilePath, archive, 0o600))

	_, _, _, err := xtractr.ExtractFile(xFile) //nolint:dogsled // only the error matters here.
	require.NoError(t, err)
}

func skipWithoutModes(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("unix file modes")
	}
}

// allowed is what the process umask leaves of mode.
func allowed(t *testing.T, mode os.FileMode) os.FileMode {
	t.Helper()

	probe := filepath.Join(t.TempDir(), "probe")
	require.NoError(t, os.Mkdir(probe, 0o777)) //nolint:gosec // reads the umask.

	info, err := os.Stat(probe)
	require.NoError(t, err)

	return mode & info.Mode().Perm()
}

func assertMode(t *testing.T, want os.FileMode, path ...string) {
	t.Helper()

	name := filepath.Join(path...)
	info, err := os.Stat(name)
	require.NoError(t, err)
	assert.Equal(t, want.String(), info.Mode().Perm().String(), name)
}

func TestPreserveMode(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	entries := []modeEntry{
		{"private/", 0o700},
		{"private/key", 0o600},
		{"private/run", 0o755},
		{"locked/", 0o555},
		{"locked/readonly", 0o444},
		{"shared/", 0o775},
		{"shared/unreadable", 0o200},
		// The file makes the folder before the folder's own entry.
		{"late/secret", 0o640},
		{"late/", 0o700},
		{"noentry/file", 0o644},
	}

	for name, archive := range map[string][]byte{
		"a.tar": modeTar(t, entries), "a.zip": modeZip(t, entries), "a.cpio": modeCPIO(t, entries),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := filepath.Join(t.TempDir(), "out")
			modeExtract(t, name, archive, &xtractr.XFile{OutputDir: out, PreserveMode: true, FileWorkers: 2})

			assertMode(t, 0o700, out, "private")
			assertMode(t, 0o600, out, "private", "key")
			assertMode(t, allowed(t, 0o755), out, "private", "run")
			assertMode(t, allowed(t, 0o755), out, "locked") // the owner has to write in it.
			assertMode(t, allowed(t, 0o444), out, "locked", "readonly")
			assertMode(t, allowed(t, 0o775), out, "shared")
			assertMode(t, 0o600, out, "shared", "unreadable")
			assertMode(t, 0o700, out, "late")
			assertMode(t, allowed(t, 0o640), out, "late", "secret")
			assertMode(t, allowed(t, xtractr.DefaultDirMode), out, "noentry")
		})
	}
}

// Without PreserveMode the configured modes are used and the archive's are not.
func TestPreserveModeOff(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	archive := modeTar(t, []modeEntry{{"dir/", 0o700}, {"dir/key", 0o600}, {"dir/run", 0o755}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{OutputDir: out, FileMode: 0o640, DirMode: 0o750})

	assertMode(t, allowed(t, 0o750), out, "dir")
	assertMode(t, allowed(t, 0o640), out, "dir", "key")
	assertMode(t, allowed(t, 0o640), out, "dir", "run")
}

// A member with no mode uses the configured one.
func TestPreserveModeMissing(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	archive := modeTar(t, []modeEntry{{"dir/", 0}, {"dir/file", 0}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{
		OutputDir: out, FileMode: 0o640, DirMode: 0o750, PreserveMode: true,
	})

	assertMode(t, allowed(t, 0o750), out, "dir")
	assertMode(t, allowed(t, 0o640), out, "dir", "file")
}

func TestPreserveModeExisting(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	dir := filepath.Join(out, "dir")

	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.Chmod(dir, 0o755)) //nolint:gosec // the mode under test.

	for _, name := range []string{"key", "tight"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600))
	}

	require.NoError(t, os.Chmod(filepath.Join(dir, "key"), 0o644)) //nolint:gosec // the mode under test.

	archive := modeTar(t, []modeEntry{{"dir/", 0o700}, {"dir/key", 0o600}, {"dir/tight", 0o644}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{OutputDir: out, PreserveMode: true})

	assertMode(t, 0o755, dir)                      // not this extract's folder.
	assertMode(t, 0o600, dir, "key")               // not left readable by others.
	assertMode(t, allowed(t, 0o644), dir, "tight") // gets the archive mode, less umask.
}

func TestPreserveModeSquashRoot(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	archive := modeTar(t, []modeEntry{{"root/", 0o755}, {"root/dir/", 0o700}, {"root/dir/key", 0o600}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{OutputDir: out, PreserveMode: true, SquashRoot: true})

	assertMode(t, 0o700, out, "dir")
	assertMode(t, 0o600, out, "dir", "key")
}

func TestQueuePreserveModeSurvivesArchivePasses(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	dir := t.TempDir()
	writeModeZip(t, filepath.Join(dir, "outer.zip"), []zipModeFile{
		{name: "outer-key", body: []byte("outer"), mode: 0o600},
		{name: "inner.zip", body: zipModeBytes(t, []zipModeFile{
			{name: "inner-key", body: []byte("inner"), mode: 0o600},
		}), mode: 0o644},
	})

	queue := xtractr.NewQueue(&xtractr.Config{Logger: &testLogger{t: t}, FileMode: 0o644, DirMode: 0o755})
	defer queue.Stop()

	item := &xtractr.Xtract{
		Name:         "preserve-mode",
		Filter:       xtractr.Filter{Path: dir},
		DeleteOrig:   true,
		PreserveMode: true,
		CBChannel:    make(chan *xtractr.Response),
	}

	_, err := queue.Extract(item)
	require.NoError(t, err)

	done := waitFinalResponse(t, item.CBChannel)
	require.NoError(t, done.Error)

	assertMode(t, 0o600, dir, "outer-key")
	assertMode(t, 0o600, dir, "inner-key")
}

// A file that already exists gets the archive's permissions, less umask, even
// when that adds bits, as tar and unzip do.
func TestPreserveModeExistingGetsArchiveMode(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	dir := filepath.Join(out, "dir")

	require.NoError(t, os.MkdirAll(dir, 0o750))

	for _, name := range []string{"run", "key"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600))
		require.NoError(t, os.Chmod(filepath.Join(dir, name), 0o644)) //nolint:gosec // the mode under test.
	}

	archive := modeTar(t, []modeEntry{{"dir/run", 0o755}, {"dir/key", 0o600}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{OutputDir: out, PreserveMode: true})

	assertMode(t, allowed(t, 0o755), dir, "run") // execute bits are added.
	assertMode(t, 0o600, dir, "key")             // and a private member is still tightened.
}

// A folder made for a member before its own entry gets the entry's mode, less
// umask, even when that adds bits DirMode left out.
func TestPreserveModeLateDirGetsArchiveMode(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	archive := modeTar(t, []modeEntry{{"shared/file", 0o644}, {"shared/", 0o775}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{OutputDir: out, DirMode: 0o700, PreserveMode: true})

	assertMode(t, allowed(t, 0o775), out, "shared")
}

// Without PreserveMode an existing file keeps its permissions.
func TestPreserveModeOffKeepsExistingMode(t *testing.T) {
	t.Parallel()
	skipWithoutModes(t)

	out := filepath.Join(t.TempDir(), "out")
	require.NoError(t, os.MkdirAll(out, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(out, "run"), []byte("old"), 0o600))
	require.NoError(t, os.Chmod(filepath.Join(out, "run"), 0o644)) //nolint:gosec // the mode under test.

	archive := modeTar(t, []modeEntry{{"run", 0o755}})
	modeExtract(t, "a.tar", archive, &xtractr.XFile{OutputDir: out})

	assertMode(t, 0o644, out, "run")
}
