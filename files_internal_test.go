package xtractr

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golift.io/asar"
)

func TestNormalizeVolumes(t *testing.T) {
	t.Parallel()

	t.Run("empty volumes falls back to cleaned entry path", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t,
			[]string{filepath.Join("test_data", "archive.rar")},
			normalizeVolumes(nil, filepath.Join(".", "test_data", "archive.rar")),
		)
	})

	t.Run("bare volume names resolve beside entry path", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t,
			[]string{
				filepath.Join("test_data", "multivol.part1.rar"),
				filepath.Join("test_data", "multivol.part2.rar"),
			},
			normalizeVolumes(
				[]string{"multivol.part1.rar", "multivol.part2.rar"},
				filepath.Join(".", "test_data", "multivol.part1.rar"),
			),
		)
	})

	t.Run("relative paths with directories are preserved", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t,
			[]string{
				filepath.Join("test_data", "multivol.7z.001"),
				filepath.Join("test_data", "multivol.7z.002"),
			},
			normalizeVolumes(
				[]string{
					filepath.Join(".", "test_data", "multivol.7z.001"),
					filepath.Join(".", "test_data", "multivol.7z.002"),
				},
				filepath.Join(".", "test_data", "multivol.7z.001"),
			),
		)
	})

	t.Run("relative paths with directories are preserved regardless of existence", func(t *testing.T) {
		t.Parallel()

		volume := filepath.Join("other", "vol.part2.rar")

		assert.Equal(t,
			[]string{volume},
			normalizeVolumes([]string{volume}, filepath.Join("test_data", "vol.part1.rar")),
		)
	})

	t.Run("absolute paths are preserved", func(t *testing.T) {
		t.Parallel()

		volume := filepath.Join(t.TempDir(), "vol.part2.rar")

		assert.Equal(t,
			[]string{volume},
			normalizeVolumes([]string{volume}, filepath.Join("test_data", "vol.part1.rar")),
		)
	})

	t.Run("reported paths are cleaned", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t,
			[]string{filepath.Join("test_data", "vol.part2.rar")},
			normalizeVolumes(
				[]string{filepath.Join(".", "other", "..", "vol.part2.rar")},
				filepath.Join(".", "test_data", "vol.part1.rar"),
			),
		)
	})

	t.Run("empty and dot volumes are dropped", func(t *testing.T) {
		t.Parallel()

		entry := filepath.Join("test_data", "vol.part1.rar")

		assert.Equal(t,
			[]string{filepath.Join("test_data", "vol.part2.rar")},
			normalizeVolumes([]string{"", ".", "vol.part2.rar"}, entry),
			"empty/dot entries must never normalize to the entry directory",
		)
	})

	t.Run("only empty volumes fall back to entry path", func(t *testing.T) {
		t.Parallel()

		entry := filepath.Join("test_data", "vol.part1.rar")

		assert.Equal(t,
			[]string{entry},
			normalizeVolumes([]string{"", "."}, entry),
		)
	})
}

// TestMkDirRefusesPreExistingSymlinkDir is the Copilot finding: mkDir used to
// MkdirAll+Chtimes a path before the containment check, so a pre-existing
// symlink in the output folder was followed (empty dirs created outside, and
// the outside directory's mtime updated) even though the call then failed.
func TestMkDirRefusesPreExistingSymlinkDir(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	out := filepath.Join(tmp, "out")
	evil := filepath.Join(tmp, "evil")

	require.NoError(t, os.MkdirAll(out, 0o750))
	require.NoError(t, os.MkdirAll(evil, 0o750))

	oldTime := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	require.NoError(t, os.Chtimes(evil, oldTime, oldTime))

	require.NoError(t, os.Symlink(evil, filepath.Join(out, "sub")))

	xFile := &XFile{FilePath: "archive.zip", OutputDir: out, DirMode: 0o755}
	err = xFile.mkDir(filepath.Join(out, "sub", "nested"), time.Now())
	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidPath)

	_, statErr := os.Stat(filepath.Join(evil, "nested"))
	require.ErrorIs(t, statErr, os.ErrNotExist, "mkDir must not create directories through the symlink")

	info, err := os.Stat(evil)
	require.NoError(t, err)
	assert.Equal(t, oldTime.Unix(), info.ModTime().Unix(), "rejected path must not be Chtimes'd")
}

// TestOpenExtractFileNameTooLongCreatesShortName is the Copilot finding: Lstat of a
// too-long name used to fall through to O_TRUNC. The exclusive-create path now
// retries the truncated name with O_EXCL / CREATE_NEW instead.
func TestOpenExtractFileNameTooLongCreatesShortName(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	long := filepath.Join(tmp, strings.Repeat("a", 300)+".txt")

	_, err := os.Lstat(long)
	if !IsErrNameTooLong(err) {
		t.Skipf("filesystem accepted a 300-byte filename (got %v)", err)
	}

	fout, usedPath, err := openExtractFile(long, 0o600)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(filepath.Base(usedPath)), nameMax)
	require.NoError(t, fout.Close())

	info, err := os.Lstat(usedPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0), info.Mode()&os.ModeSymlink)
	assert.True(t, info.Mode().IsRegular())
}

// TestWriteExtractFileNameTooLongDoesNotFollowTruncatedSymlink plants a symlink
// at the truncated name, then writes a too-long path. The victim must stay intact.
func TestWriteExtractFileNameTooLongDoesNotFollowTruncatedSymlink(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	long := filepath.Join(tmp, strings.Repeat("a", 300)+".txt")

	_, err = os.Lstat(long)
	if !IsErrNameTooLong(err) {
		t.Skipf("filesystem accepted a 300-byte filename (got %v)", err)
	}

	victim := filepath.Join(tmp, "victim")
	require.NoError(t, os.WriteFile(victim, []byte("secret"), 0o600))

	short, err := TruncatePathForFS(long)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(victim, short))

	require.NoError(t, writeExtractFile(long, []byte("payload"), 0o600))

	got, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, []byte("secret"), got, "must not follow symlink at truncated path")
}

func TestOpenExtractFileReplacesSymlink(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	victim := filepath.Join(tmp, "victim")
	require.NoError(t, os.WriteFile(victim, []byte("secret"), 0o600))

	dest := filepath.Join(tmp, "track.flac")
	require.NoError(t, os.Symlink(victim, dest))

	fout, usedPath, err := openExtractFile(dest, 0o600)
	require.NoError(t, err)
	assert.Equal(t, dest, usedPath)

	_, err = fout.WriteString("track")
	require.NoError(t, err)
	require.NoError(t, fout.Close())

	got, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, []byte("secret"), got, "must not follow destPath symlink")

	written, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, []byte("track"), written)

	info, err := os.Lstat(dest)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0), info.Mode()&os.ModeSymlink)
}

func TestOpenExtractFileReplacesDirectorySymlink(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	dir := filepath.Join(tmp, "dir")
	require.NoError(t, os.Mkdir(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "inside"), []byte("keep"), 0o600))

	dest := filepath.Join(tmp, "member")
	require.NoError(t, os.Symlink(dir, dest))

	fout, usedPath, err := openExtractFile(dest, 0o600)
	require.NoError(t, err)
	assert.Equal(t, dest, usedPath)

	_, err = fout.WriteString("payload")
	require.NoError(t, err)
	require.NoError(t, fout.Close())

	got, err := os.ReadFile(filepath.Join(dir, "inside"))
	require.NoError(t, err)
	assert.Equal(t, []byte("keep"), got, "must not follow a directory symlink/junction")

	written, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, []byte("payload"), written)

	info, err := os.Lstat(dest)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0), info.Mode()&os.ModeSymlink)
	assert.True(t, info.Mode().IsRegular())
}

func TestOpenExtractFileRefusesDirectory(t *testing.T) {
	t.Parallel()

	dest := t.TempDir()
	marker := filepath.Join(dest, "keep")
	require.NoError(t, os.WriteFile(marker, []byte("keep"), 0o600))

	_, _, err := openExtractFile(dest, 0o600)
	require.Error(t, err)

	got, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, []byte("keep"), got)
}

func TestOpenFileNoFollowDoesNotFollowSymlink(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	victim := filepath.Join(tmp, "victim")
	require.NoError(t, os.WriteFile(victim, []byte("secret"), 0o600))

	dest := filepath.Join(tmp, "track.flac")
	require.NoError(t, os.Symlink(victim, dest))

	_, err = openFileNoFollow(dest, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	require.Error(t, err)
	require.ErrorIs(t, err, errExtractSymlink)

	got, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, []byte("secret"), got, "O_TRUNC must not follow a final-component symlink")

	info, err := os.Lstat(dest)
	require.NoError(t, err)
	assert.NotEqual(t, os.FileMode(0), info.Mode()&os.ModeSymlink, "symlink should still be present")
}

func TestOpenExtractFileTruncatesRegularFile(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "track.flac")
	require.NoError(t, os.WriteFile(dest, []byte("old payload"), 0o600))

	fout, usedPath, err := openExtractFile(dest, 0o600)
	require.NoError(t, err)
	assert.Equal(t, dest, usedPath)

	_, err = fout.WriteString("new")
	require.NoError(t, err)
	require.NoError(t, fout.Close())

	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, []byte("new"), got)
}

// TestOpenExtractFileRetriesWhenOpenSeesSymlink is the qwen finding: Lstat (or
// exclusive-create EEXIST) can observe a regular file while the no-follow open
// of that name sees a symlink planted in the window. The retry must unlink and
// exclusive-create, never write through the link.
func TestOpenExtractFileRetriesWhenOpenSeesSymlink(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	victim := filepath.Join(tmp, "victim")
	require.NoError(t, os.WriteFile(victim, []byte("secret"), 0o600))

	dest := filepath.Join(tmp, "track.flac")
	require.NoError(t, os.WriteFile(dest, []byte("old"), 0o600))

	calls := 0
	opener := func(path string, flags int, mode os.FileMode) (*os.File, error) {
		calls++

		if flags&os.O_EXCL != 0 && calls == 1 {
			return nil, os.ErrExist
		}

		if flags&os.O_EXCL == 0 && calls == 2 {
			require.NoError(t, os.Remove(dest))
			require.NoError(t, os.Symlink(victim, dest))

			return nil, errExtractSymlink
		}

		return openFileNoFollow(path, flags, mode)
	}

	fout, usedPath, _, err := openExtractFileWith(opener, dest, 0o600)
	require.NoError(t, err)
	assert.Equal(t, dest, usedPath)
	assert.GreaterOrEqual(t, calls, 3)

	_, err = fout.WriteString("track")
	require.NoError(t, err)
	require.NoError(t, fout.Close())

	got, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, []byte("secret"), got, "retry must not follow the planted symlink")

	written, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, []byte("track"), written)

	info, err := os.Lstat(dest)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0), info.Mode()&os.ModeSymlink)
}

func TestOpenExtractFileRetriesWhenFileVanishes(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "track.flac")
	calls := 0
	opener := func(path string, flags int, mode os.FileMode) (*os.File, error) {
		calls++

		if flags&os.O_EXCL != 0 && calls == 1 {
			return nil, os.ErrExist
		}

		if flags&os.O_EXCL == 0 && calls == 2 {
			return nil, os.ErrNotExist
		}

		return openFileNoFollow(path, flags, mode)
	}

	fout, usedPath, _, err := openExtractFileWith(opener, dest, 0o600)
	require.NoError(t, err)
	assert.Equal(t, dest, usedPath)
	assert.GreaterOrEqual(t, calls, 3)
	require.NoError(t, fout.Close())

	info, err := os.Lstat(dest)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
}

func TestOpenExtractFileConflictExhaustion(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "track.flac")
	opener := func(string, int, os.FileMode) (*os.File, error) {
		return nil, errExtractSymlink
	}

	fopened, _, created, err := openExtractFileWith(opener, dest, 0o600)

	require.Nil(t, fopened)
	require.False(t, created)
	require.ErrorIs(t, err, errExtractConflict)
	require.ErrorIs(t, err, errExtractSymlink)
}

func TestOpenExtractFileNotExistExhaustion(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "track.flac")
	opener := func(string, int, os.FileMode) (*os.File, error) {
		return nil, os.ErrNotExist
	}

	fopened, _, created, err := openExtractFileWith(opener, dest, 0o600)

	require.Nil(t, fopened)
	require.False(t, created)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotErrorIs(t, err, errExtractConflict)
}

func TestMoveFilesUsesProvidedDirMode(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permission bits")
	}

	fromDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(fromDir, "a.txt"), []byte("hi"), 0o600))

	dest := filepath.Join(t.TempDir(), "dest")
	_, err := moveFiles(NoLogger(), 0o700, fromDir, dest, false, "")
	require.NoError(t, err)

	info, err := os.Stat(dest)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(),
		"DirMode must reach MkdirAll when the dest does not already exist")
}

func TestBindMoveFilesUsesXFileDirMode(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permission bits")
	}

	fromDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(fromDir, "a.txt"), []byte("hi"), 0o600))

	xFile := &XFile{
		DirMode: 0o700,
		log:     NoLogger(),
	}
	xFile.bindMoveFiles()

	dest := filepath.Join(t.TempDir(), "dest")
	_, err := xFile.moveFiles(fromDir, dest, false)
	require.NoError(t, err)

	info, err := os.Stat(dest)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestMoveFilesZeroDirModeUsesDefault(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permission bits")
	}

	fromDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(fromDir, "a.txt"), []byte("hi"), 0o600))

	dest := filepath.Join(t.TempDir(), "dest")
	_, err := moveFiles(NoLogger(), 0, fromDir, dest, false, "")
	require.NoError(t, err)

	info, err := os.Stat(dest)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(DefaultDirMode).Perm(), info.Mode().Perm())
}

func TestSquashRootLeavesSingleFile(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	path := filepath.Join(out, "a.txt")
	require.NoError(t, os.WriteFile(path, []byte("hi"), 0o600))

	xFile := &XFile{
		OutputDir:  out,
		SquashRoot: true,
		log:        NoLogger(),
	}
	xFile.bindMoveFiles()

	got, err := xFile.squashRoot([]string{path})
	require.NoError(t, err)
	assert.Equal(t, []string{path}, got)

	_, err = os.Stat(path)
	require.NoError(t, err, "SquashRoot must not delete a lone extracted file")
}

func TestSquashRootMovesSingleDirectory(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	nested := filepath.Join(out, "root")
	require.NoError(t, os.Mkdir(nested, 0o700))
	inner := filepath.Join(nested, "a.txt")
	require.NoError(t, os.WriteFile(inner, []byte("hi"), 0o600))

	xFile := &XFile{
		OutputDir:  out,
		SquashRoot: true,
		DirMode:    0o755,
		log:        NoLogger(),
	}
	xFile.bindMoveFiles()

	got, err := xFile.squashRoot([]string{inner})
	require.NoError(t, err)

	dest := filepath.Join(out, "a.txt")
	assert.Equal(t, []string{dest}, got)
	require.FileExists(t, dest)

	_, err = os.Stat(nested)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestMoveFilesDoesNotDeleteSourceFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "a.txt")
	require.NoError(t, os.WriteFile(src, []byte("hi"), 0o600))

	got, err := moveFiles(NoLogger(), 0o755, src, dir, false, "")
	require.NoError(t, err)
	assert.Equal(t, []string{src}, got.NewFiles)
	require.FileExists(t, src)
}

func TestMkDirCountsEachMissingComponent(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	xFile := &XFile{FilePath: "a.zip", OutputDir: out, MaxFiles: 2, DirMode: 0o755}
	xFile.newProgress(0, 0, 0)

	err := xFile.mkDir(filepath.Join(out, "a", "b", "c"), time.Now())
	require.ErrorIs(t, err, ErrMaxFiles)
	require.DirExists(t, filepath.Join(out, "a"))
	require.DirExists(t, filepath.Join(out, "a", "b"))
	require.NoDirExists(t, filepath.Join(out, "a", "b", "c"))
}

// A member that fails mid-write is removed and gives its MaxFiles slot back,
// as an undone directory or link does. The bytes stay counted: ExtractFile
// reads either as the format having been recognized, and a cap stays spent.
func TestWriteFileRemovedPartialReturnsFilesSlot(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	xFile := &XFile{FilePath: "a.tar", OutputDir: out, FileMode: 0o644, DirMode: 0o755}
	xFile.newProgress(0, 0, 0)

	const partial = "partial"

	member := filepath.Join(out, "member")
	data := io.MultiReader(strings.NewReader(partial), iotest.ErrReader(io.ErrUnexpectedEOF))

	_, err := xFile.write(&file{Path: member, Data: data, FileMode: 0o644})
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.NoFileExists(t, member)
	require.Equal(t, 0, xFile.prog.Files)
	require.Equal(t, uint64(len(partial)), xFile.prog.Wrote)
}

func TestMkDirExistingFileIsNotDirectory(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	filePath := filepath.Join(out, "notdir")
	require.NoError(t, os.WriteFile(filePath, []byte("x"), 0o600))

	oldTime := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	require.NoError(t, os.Chtimes(filePath, oldTime, oldTime))

	xFile := &XFile{FilePath: "a.zip", OutputDir: out, DirMode: 0o755}
	err := xFile.mkDir(filePath, time.Now())
	require.ErrorIs(t, err, errNotDirectory)

	info, err := os.Stat(filePath)
	require.NoError(t, err)
	assert.Equal(t, oldTime.Unix(), info.ModTime().Unix(), "rejected file must not be Chtimes'd")
	assert.False(t, info.IsDir())
}

func TestCreateSymlinkRemovesWhenMaxFilesExceeded(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	err := os.Symlink("target", filepath.Join(dir, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	xFile := &XFile{FilePath: "a.zip", OutputDir: dir, MaxFiles: 1, DirMode: 0o755}
	xFile.newProgress(0, 0, 0)
	require.NoError(t, xFile.countExtracted())

	link := filepath.Join(dir, "link")
	err = xFile.createSymlink(link, "target")
	require.ErrorIs(t, err, ErrMaxFiles)

	_, statErr := os.Lstat(link)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestCreateHardLinkRemovesWhenMaxFilesExceeded(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "real"), []byte("x"), 0o600))

	xFile := &XFile{FilePath: "a.zip", OutputDir: dir, MaxFiles: 1, DirMode: 0o755}
	xFile.newProgress(0, 0, 0)
	require.NoError(t, xFile.countExtracted())

	link := filepath.Join(dir, "link")

	err := xFile.createHardLink(link, "real")
	if err != nil && !errors.Is(err, ErrMaxFiles) {
		t.Skipf("hard links and symlink fallback unavailable: %v", err)
	}

	require.ErrorIs(t, err, ErrMaxFiles)

	_, statErr := os.Lstat(link)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestDebDoesNotReextractAsAr(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	debPath := filepath.Join(dir, "pkg.deb")
	require.NoError(t, os.WriteFile(debPath, []byte("!<arch>\nnot-a-header"), 0o600))

	reads := func(run func(*XFile) error) int {
		t.Helper()

		var calls int

		xFile := &XFile{
			FilePath:  debPath,
			OutputDir: t.TempDir(),
			FileMode:  DefaultFileMode,
			DirMode:   DefaultDirMode,
			Progress:  func(Progress) { calls++ },
		}
		require.Error(t, run(xFile))

		return calls
	}

	once := reads(func(xFile *XFile) error {
		_, _, err := ExtractAr(xFile)
		return err
	})
	require.Positive(t, once)

	again := reads(func(xFile *XFile) error {
		_, _, _, err := ExtractFile(xFile)
		return err
	})
	require.Equal(t, once, again)
}

// An XFile's own budget describes one ExtractFile call and is dropped by the
// next; a shared budget is the job's and stays.
func TestExtractFileStartsOwnBudgetPerCall(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "nope.dat")
	require.NoError(t, os.WriteFile(path, []byte("not an archive"), 0o600))

	xFile := &XFile{
		FilePath:  path,
		OutputDir: filepath.Join(dir, "out"),
		FileMode:  DefaultFileMode,
		DirMode:   DefaultDirMode,
	}
	xFile.newProgress(0, 0, 0)

	_, _, _, err := ExtractFile(xFile) //nolint:dogsled // only the error matters here.
	require.ErrorIs(t, err, ErrUnknownArchiveType)
	require.Nil(t, xFile.prog, "an earlier own budget is dropped")

	shared := newSharedBudget()
	xFile.prog = shared

	_, _, _, err = ExtractFile(xFile) //nolint:dogsled // only the error matters here.
	require.ErrorIs(t, err, ErrUnknownArchiveType)
	require.Same(t, shared, xFile.prog, "a shared budget stays")
}

func TestUnknownArchiveTypeMentionsPathOnce(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "nope.dat")
	require.NoError(t, os.WriteFile(path, []byte("not an archive"), 0o600))

	_, _, _, err := ExtractFile(&XFile{ //nolint:dogsled // only the error matters here.
		FilePath:  path,
		OutputDir: filepath.Join(dir, "out"),
		FileMode:  DefaultFileMode,
		DirMode:   DefaultDirMode,
	})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrUnknownArchiveType)
	require.Equal(t, 1, strings.Count(err.Error(), path))
}

func TestSafeFileModeKeepsArchiveExecuteBits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		current os.FileMode
		mode    os.FileMode
		want    os.FileMode
	}{
		{name: "scene file uses the configured mode", current: 0o644, mode: 0o660, want: 0o660},
		{name: "scene file gains other write from the configured mode", current: 0o644, mode: 0o666, want: 0o666},
		{name: "configured mode replaces an owner-only file", current: 0o600, mode: 0o644, want: 0o644},
		{name: "group write keeps group execute", current: 0o755, mode: 0o660, want: 0o770},
		{name: "other write keeps other execute", current: 0o755, mode: 0o666, want: 0o777},
		{name: "owner-only mode keeps only owner execute", current: 0o755, mode: 0o600, want: 0o700},
		{name: "read access keeps execute", current: 0o755, mode: 0o644, want: 0o755},
		{name: "scene file stays a scene file", current: 0o644, mode: 0o644, want: 0o644},
		{name: "missing archive mode uses the configured mode", current: 0, mode: 0o660, want: 0o660},
		{name: "execute-only mode keeps group execute", current: 0o111, mode: 0o660, want: 0o770},
		{name: "execute-only mode keeps other execute when other can read", current: 0o111, mode: 0o644, want: 0o755},
		{name: "configured mode replaces a read-only archive mode", current: 0o044, mode: 0o660, want: 0o660},
		{name: "configured setgid is not added", current: 0o644, mode: os.ModeSetgid | 0o660, want: 0o660},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := (&XFile{FileMode: test.mode, PreserveExec: true}).fileMode(test.current)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestSafeFileModeIgnoresArchiveExecuteBits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		current os.FileMode
		mode    os.FileMode
		want    os.FileMode
	}{
		{name: "scene file uses the configured mode", current: 0o644, mode: 0o660, want: 0o660},
		{name: "archived execute is not added to group write", current: 0o755, mode: 0o660, want: 0o660},
		{name: "archived execute is not added to read mode", current: 0o755, mode: 0o644, want: 0o644},
		{name: "execute-only archive uses the configured mode", current: 0o111, mode: 0o660, want: 0o660},
		{name: "zero configured mode uses the default", current: 0o755, mode: 0, want: DefaultFileMode},
		{name: "configured setuid is discarded", current: 0o644, mode: os.ModeSetuid | 0o755, want: 0o755},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := (&XFile{FileMode: test.mode}).fileMode(test.current)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestParseConfigDropsSpecialModeBits(t *testing.T) {
	t.Parallel()

	app := parseConfig(&Config{
		FileMode: os.ModeSetuid | 0o755,
		DirMode:  os.ModeSetgid | 0o775,
	})

	assert.Equal(t, os.FileMode(0o755), app.config.FileMode)
	assert.Equal(t, os.FileMode(0o775), app.config.DirMode)

	zero := parseConfig(&Config{})
	assert.Equal(t, os.FileMode(DefaultFileMode), zero.config.FileMode)
	assert.Equal(t, os.FileMode(DefaultDirMode), zero.config.DirMode)
}

func TestASARFileModeStoresExecuteOnly(t *testing.T) {
	t.Parallel()

	assert.Equal(t, os.FileMode(0), (&XFile{}).asarFileMode(&asar.File{}))
	assert.Equal(t, os.FileMode(0o111), (&XFile{}).asarFileMode(&asar.File{Executable: true}))

	// The flag is not a mode by itself, so PreserveMode adds it to FileMode.
	preserve := &XFile{FileMode: 0o640, PreserveMode: true}
	assert.Equal(t, os.FileMode(0o750), preserve.fileMode(preserve.asarFileMode(&asar.File{Executable: true})))
	assert.Equal(t, os.FileMode(0o640), preserve.fileMode(preserve.asarFileMode(&asar.File{})))
}

func TestDirModeUsesConfiguredMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		mode os.FileMode
		want os.FileMode
	}{
		{name: "configured mode is kept", mode: 0o770, want: 0o770},
		{name: "zero configured mode uses the default", mode: 0, want: DefaultDirMode},
		{name: "configured setgid is discarded", mode: os.ModeSetgid | 0o775, want: 0o775},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := (&XFile{DirMode: test.mode}).dirMode()
			assert.Equal(t, test.want, got)
		})
	}
}
