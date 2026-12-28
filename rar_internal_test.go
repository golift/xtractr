package xtractr

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// tryRAR copies the attempt tracker back onto the caller's XFile. Without that
// assignment, ExtractRAR's passwordless fallback left prog on a stack copy, and
// ExtractFile's signature retry resumed from the pre-final counters.
func TestTryRARCopiesProgress(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	err := os.Symlink("target", filepath.Join(tmp, "symlink-probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	xFile := &XFile{
		FilePath:  filepath.Join("test_data", "symlink.rar"),
		OutputDir: t.TempDir(),
		FileMode:  DefaultFileMode,
		DirMode:   DefaultDirMode,
	}
	stale := xFile.newProgress(0, 1, 0)
	stale.Wrote = 99
	stale.Files = 7

	size, files, _, err := tryRAR(xFile, "")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	require.NotNil(t, xFile.prog)
	require.NotSame(t, stale, xFile.prog, "passwordless extract must install the attempt tracker")
	require.Equal(t, size, xFile.prog.Wrote)
}

func TestRARCopyTempRemoveKeepsRedirectedParent(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	out := filepath.Join(root, "out")
	sub := filepath.Join(out, "sub")
	outside := filepath.Join(root, "outside")

	require.NoError(t, os.MkdirAll(sub, 0o750))
	require.NoError(t, os.MkdirAll(outside, 0o750))

	tmp := filepath.Join(sub, ".xtractr_rar_copy_test")
	require.NoError(t, os.WriteFile(tmp, []byte("copy"), 0o600))

	info, err := os.Lstat(tmp)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, info))

	err = os.Rename(sub, filepath.Join(out, "aside"))
	require.NoError(t, err)

	err = os.Symlink(outside, sub)
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	victim := filepath.Join(outside, ".xtractr_rar_copy_test")
	require.NoError(t, os.WriteFile(victim, []byte("keep me"), 0o600))

	outputFile{path: tmp, info: info}.remove()

	data, err := os.ReadFile(victim)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(data))
}

func TestPlaceRARFileCopyRejectsReplacedTemp(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	tmp := filepath.Join(out, ".xtractr_rar_copy_test")
	dest := filepath.Join(out, "c.mkv")

	require.NoError(t, os.WriteFile(tmp, []byte("copy"), 0o600))

	info, err := os.Lstat(tmp)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, info))

	aside := filepath.Join(out, "aside")
	require.NoError(t, os.Rename(tmp, aside))
	require.NoError(t, os.WriteFile(tmp, []byte("someone else's"), 0o600))

	xFile := &XFile{FilePath: "archive.rar", OutputDir: out}
	err = xFile.placeRARFileCopy(outputFile{path: tmp, info: info}, dest, map[string]rarMemberRef{}, "c.mkv")
	require.ErrorIs(t, err, ErrInvalidPath)
	require.NoFileExists(t, dest)

	data, err := os.ReadFile(tmp)
	require.NoError(t, err)
	require.Equal(t, "someone else's", string(data))
}

func TestResolveExtractedFallbackKeepsRecordedIdentity(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	one := filepath.Join(out, "one")
	two := filepath.Join(out, "two")

	require.NoError(t, os.MkdirAll(one, 0o750))
	require.NoError(t, os.MkdirAll(two, 0o750))

	original := filepath.Join(one, "a.mkv")
	require.NoError(t, os.WriteFile(original, []byte("extracted"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(two, "a.mkv"), []byte("preexisting"), 0o600))

	alias := filepath.Join(out, "alias")

	err := os.Symlink(one, alias)
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	recorded := filepath.Join(alias, "a.mkv")
	info, err := os.Lstat(recorded)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, info))

	require.NoError(t, os.Remove(alias))
	require.NoError(t, os.Symlink(two, alias))

	link := filepath.Join(out, "copy.lnk")
	require.NoError(t, os.Symlink(filepath.Join("alias", "a.mkv"), link))

	xFile := &XFile{FilePath: "archive.rar", OutputDir: out}
	_, err = xFile.resolveExtractedFallback(link, map[string]rarMemberRef{
		recorded: {path: recorded, info: info},
	})
	require.ErrorIs(t, err, ErrLinkTarget)
}

func TestRememberRAROutputKeepsOpenIdentity(t *testing.T) {
	t.Parallel()

	outDir := t.TempDir()
	path := filepath.Join(outDir, "a.mkv")
	xFile := &XFile{
		FilePath:  "archive.rar",
		OutputDir: outDir,
		FileMode:  DefaultFileMode,
		DirMode:   DefaultDirMode,
	}

	_, out, err := xFile.writeMember(&file{
		Path:     path,
		Data:     bytes.NewReader([]byte("extracted")),
		FileMode: DefaultFileMode,
	}, false)
	require.NoError(t, err)

	extracted := map[string]rarMemberRef{}
	xFile.rememberRAROutput(extracted, path, out)

	require.NoError(t, os.Rename(path, filepath.Join(outDir, "aside.mkv")))
	require.NoError(t, os.WriteFile(path, []byte("preexisting"), 0o600))

	err = xFile.checkRARMemberIdentity(extracted[path], "a.mkv")
	require.ErrorIs(t, err, ErrLinkTarget)
}

func TestOpenExtractedRegularRejectsReplacedTarget(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	target := filepath.Join(out, "a.mkv")
	require.NoError(t, os.WriteFile(target, []byte("extracted"), 0o600))

	info, err := os.Lstat(target)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, info))

	require.NoError(t, os.Rename(target, filepath.Join(out, "aside.mkv")))
	require.NoError(t, os.WriteFile(target, []byte("preexisting"), 0o600))

	xFile := &XFile{FilePath: "archive.rar", OutputDir: out}

	src, err := xFile.openExtractedRegular(rarMemberRef{path: target, info: info}, nil)
	if src != nil {
		_ = src.Close()
	}

	require.ErrorIs(t, err, ErrLinkTarget)
}

func TestLinkExtractedHardLinkRejectsReplacedTarget(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	target := filepath.Join(out, "a.mkv")
	dest := filepath.Join(out, "b.mkv")

	require.NoError(t, os.WriteFile(target, []byte("extracted"), 0o600))

	info, err := os.Lstat(target)
	require.NoError(t, err)
	require.True(t, os.SameFile(info, info))

	require.NoError(t, os.Rename(target, filepath.Join(out, "aside.mkv")))
	require.NoError(t, os.WriteFile(target, []byte("preexisting"), 0o600))

	xFile := &XFile{
		FilePath:  "archive.rar",
		OutputDir: out,
		FileMode:  DefaultFileMode,
		DirMode:   DefaultDirMode,
	}
	err = xFile.linkExtractedHardLink(
		&file{Path: dest, Linkname: "a.mkv"}, rarMemberRef{path: target, info: info}, map[string]rarMemberRef{}, "b.mkv",
	)
	require.ErrorIs(t, err, ErrLinkTarget)
	require.NoFileExists(t, dest)
	require.Equal(t, "preexisting", readInternal(t, target))
}

func readInternal(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(data)
}

func TestOpenExtractedRegularFollowsHardLinkFallback(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	target := filepath.Join(out, "a.mkv")
	fallback := filepath.Join(out, "b.mkv")

	require.NoError(t, os.WriteFile(target, []byte("the movie data"), 0o600))

	err := os.Symlink("a.mkv", fallback)
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	xFile := &XFile{FilePath: "archive.rar", OutputDir: out}
	src, err := xFile.openExtractedRegular(rarMemberRef{path: fallback}, map[string]rarMemberRef{
		target:   {path: target},
		fallback: {path: fallback},
	})
	require.NoError(t, err)

	defer src.Close()

	data := make([]byte, 14)
	n, err := src.Read(data)
	require.NoError(t, err)
	require.Equal(t, "the movie data", string(data[:n]))
}
