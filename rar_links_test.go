package xtractr_test

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golift.io/xtractr"
)

const rarLinkPayload = "the movie data"

func TestExtractRARHardLink(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	size, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  filepath.Join("test_data", "hardlink.rar"),
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Equal(t, uint64(len(rarLinkPayload)), size)
	require.Len(t, files, 2)

	first := filepath.Join(out, "a.mkv")
	second := filepath.Join(out, "b.mkv")

	require.Equal(t, rarLinkPayload, readExtracted(t, first))
	require.Equal(t, rarLinkPayload, readExtracted(t, second))

	firstInfo, err := os.Lstat(first)
	require.NoError(t, err)
	secondInfo, err := os.Lstat(second)
	require.NoError(t, err)

	if secondInfo.Mode()&os.ModeSymlink == 0 {
		require.True(t, os.SameFile(firstInfo, secondInfo), "hard link must share the extracted file")
	}
}

func TestExtractRARHardLinkNested(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  filepath.Join("test_data", "hardlink-nested.rar"),
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, "nested data", readExtracted(t, filepath.Join(out, "dir", "a.mkv")))
	require.Equal(t, "nested data", readExtracted(t, filepath.Join(out, "dir", "b.mkv")))
}

func TestExtractRARFileCopy(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	size, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  filepath.Join("test_data", "filecopy.rar"),
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Equal(t, uint64(2*len(rarLinkPayload)), size)
	require.Len(t, files, 2)

	first := filepath.Join(out, "a.mkv")
	second := filepath.Join(out, "c.mkv")

	require.Equal(t, rarLinkPayload, readExtracted(t, first))
	require.Equal(t, rarLinkPayload, readExtracted(t, second))

	firstInfo, err := os.Lstat(first)
	require.NoError(t, err)
	secondInfo, err := os.Lstat(second)
	require.NoError(t, err)
	require.False(t, os.SameFile(firstInfo, secondInfo), "identical-file copy must be a separate file")

	require.NoError(t, os.WriteFile(second, []byte("changed"), 0o600))
	require.Equal(t, rarLinkPayload, readExtracted(t, first))
}

func TestExtractRARLinkMissingTarget(t *testing.T) {
	t.Parallel()

	for _, archive := range []string{"hardlink.rar", "filecopy.rar"} {
		t.Run(archive, func(t *testing.T) {
			t.Parallel()

			src := rewriteRAR5LinkTarget(t, archive, "a.mkv", "z.mkv")
			_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{
				FilePath:  src,
				OutputDir: t.TempDir(),
				FileMode:  xtractr.DefaultFileMode,
				DirMode:   xtractr.DefaultDirMode,
			})
			require.ErrorIs(t, err, xtractr.ErrLinkTarget)
		})
	}
}

func TestExtractRARLinkIgnoresPreexistingTarget(t *testing.T) {
	t.Parallel()

	for _, archive := range []string{"hardlink.rar", "filecopy.rar"} {
		t.Run(archive, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			preexisting := filepath.Join(out, "z.mkv")
			require.NoError(t, os.WriteFile(preexisting, []byte("already here"), 0o600))

			src := rewriteRAR5LinkTarget(t, archive, "a.mkv", "z.mkv")
			_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{
				FilePath:  src,
				OutputDir: out,
				FileMode:  xtractr.DefaultFileMode,
				DirMode:   xtractr.DefaultDirMode,
			})
			require.ErrorIs(t, err, xtractr.ErrLinkTarget)
			require.Equal(t, "already here", readExtracted(t, preexisting))
			require.NoFileExists(t, filepath.Join(out, "b.mkv"))
			require.NoFileExists(t, filepath.Join(out, "c.mkv"))
		})
	}
}

func TestExtractRARFileCopyKeepsAliasedSource(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	first := filepath.Join(out, "a.mkv")
	second := filepath.Join(out, "c.mkv")

	require.NoError(t, os.WriteFile(first, []byte("old alias data"), 0o600))
	require.NoError(t, os.Link(first, second))

	_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{ //nolint:dogsled // the extracted files are checked on disk.
		FilePath:  filepath.Join("test_data", "filecopy.rar"),
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Equal(t, rarLinkPayload, readExtracted(t, first))
	require.Equal(t, rarLinkPayload, readExtracted(t, second))

	firstInfo, err := os.Lstat(first)
	require.NoError(t, err)
	secondInfo, err := os.Lstat(second)
	require.NoError(t, err)
	require.False(t, os.SameFile(firstInfo, secondInfo), "identical-file copy must replace an aliased destination")
}

func TestExtractRARFileCopySelf(t *testing.T) {
	t.Parallel()

	src := rewriteRAR5LinkTarget(t, "filecopy.rar", "c.mkv", "a.mkv")
	out := t.TempDir()
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "a.mkv")))
}

func TestExtractRARLinkEscapesOutput(t *testing.T) {
	t.Parallel()

	for _, archive := range []string{"hardlink.rar", "filecopy.rar"} {
		t.Run(archive, func(t *testing.T) {
			t.Parallel()

			src := rewriteRAR5LinkTarget(t, archive, "a.mkv", "../xx")
			_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{
				FilePath:  src,
				OutputDir: t.TempDir(),
				FileMode:  xtractr.DefaultFileMode,
				DirMode:   xtractr.DefaultDirMode,
			})
			require.ErrorIs(t, err, xtractr.ErrInvalidPath)
		})
	}
}

func TestSkipExtensionRARReplacedLink(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:       filepath.Join("test_data", "hardlink-replace.rar"),
		OutputDir:      out,
		FileMode:       xtractr.DefaultFileMode,
		DirMode:        xtractr.DefaultDirMode,
		SkipExtensions: []string{"exe"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(out, "b.mkv"), filepath.Join(out, "c.mkv")}, files)
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "b.mkv")))
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "c.mkv")))
	require.NoFileExists(t, filepath.Join(out, "a.exe"))
}

func TestExtractRARHardLinkSelf(t *testing.T) {
	t.Parallel()

	src := rewriteRAR5LinkTarget(t, "hardlink.rar", "b.mkv", "a.mkv")
	out := t.TempDir()
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Len(t, files, 2)

	info, err := os.Lstat(filepath.Join(out, "a.mkv"))
	require.NoError(t, err)
	require.Zero(t, info.Mode()&os.ModeSymlink)
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "a.mkv")))
}

func TestExtractRARFileCopyDoesNotRewriteAliasedSibling(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	sibling := filepath.Join(out, "b.mkv")
	dest := filepath.Join(out, "c.mkv")

	require.NoError(t, os.WriteFile(sibling, []byte("keep sibling"), 0o600))
	require.NoError(t, os.Link(sibling, dest))

	_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{ //nolint:dogsled // the extracted files are checked on disk.
		FilePath:  filepath.Join("test_data", "filecopy.rar"),
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Equal(t, rarLinkPayload, readExtracted(t, dest))
	require.Equal(t, "keep sibling", readExtracted(t, sibling))

	siblingInfo, err := os.Lstat(sibling)
	require.NoError(t, err)
	destInfo, err := os.Lstat(dest)
	require.NoError(t, err)
	require.False(t, os.SameFile(siblingInfo, destInfo))
}

func TestExtractRARFileCopyRejectsEscapedParent(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	out := filepath.Join(root, "out")
	outside := filepath.Join(root, "outside")

	require.NoError(t, os.MkdirAll(out, 0o750))
	require.NoError(t, os.MkdirAll(outside, 0o750))

	src := writeRAR5(t,
		rar5Member{name: "a.mkv", data: []byte(rarLinkPayload)},
		rar5Member{name: "sub/c.mkv", linkType: 5, target: "a.mkv"},
	)

	require.NoError(t, os.Symlink(outside, filepath.Join(out, "sub")))
	victim := filepath.Join(outside, "c.mkv")
	require.NoError(t, os.WriteFile(victim, []byte("outside"), 0o600))

	_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{ //nolint:dogsled // only the error and victim matter here.
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.ErrorIs(t, err, xtractr.ErrInvalidPath)
	require.Equal(t, "outside", readExtracted(t, victim))
}

func TestExtractRAREmptySymlinkIsNotExtracted(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	preexisting := filepath.Join(out, "empty.lnk")
	require.NoError(t, os.WriteFile(preexisting, []byte("keep me"), 0o600))

	src := writeRAR5(t,
		rar5Member{name: "empty.lnk", linkType: 1},
		rar5Member{name: "copy.mkv", linkType: 5, target: "empty.lnk"},
	)
	_, _, _, err := xtractr.ExtractRAR(&xtractr.XFile{ //nolint:dogsled // only the error matters here.
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.ErrorIs(t, err, xtractr.ErrLinkTarget)
	require.Equal(t, "keep me", readExtracted(t, preexisting))
}

func TestExtractRARLongNameLinkTarget(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	long := filepath.Join(out, string(bytes.Repeat([]byte("n"), 300))+".mkv")

	_, err := os.Lstat(long)
	if !xtractr.IsErrNameTooLong(err) {
		t.Skipf("filesystem accepted a 300-byte filename (got %v)", err)
	}

	src := writeRAR5(t,
		rar5Member{name: filepath.Base(long), data: []byte(rarLinkPayload)},
		rar5Member{name: "short.mkv", linkType: 4, target: filepath.Base(long)},
		rar5Member{name: "copy.mkv", linkType: 5, target: filepath.Base(long)},
	)
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Len(t, files, 3)
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "short.mkv")))
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "copy.mkv")))
}

func TestExtractRARHardLinkThroughDirSymlink(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	realDir := filepath.Join(out, "real")
	require.NoError(t, os.MkdirAll(realDir, 0o750))

	err := os.Symlink(realDir, filepath.Join(out, "alias"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	src := writeRAR5(t,
		rar5Member{name: "real/a.mkv", data: []byte(rarLinkPayload)},
		rar5Member{name: "alias/a.mkv", linkType: 4, target: "real/a.mkv"},
	)
	_, _, _, err = xtractr.ExtractRAR(&xtractr.XFile{ //nolint:dogsled // the extracted file is checked on disk.
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)

	info, err := os.Lstat(filepath.Join(realDir, "a.mkv"))
	require.NoError(t, err)
	require.Zero(t, info.Mode()&os.ModeSymlink)
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(realDir, "a.mkv")))
}

func TestSkipExtensionRARLongSkippedLink(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	long := filepath.Join(out, string(bytes.Repeat([]byte("n"), 300))+".mkv")

	_, err := os.Lstat(long)
	if !xtractr.IsErrNameTooLong(err) {
		t.Skipf("filesystem accepted a 300-byte filename (got %v)", err)
	}

	src := writeRAR5(t,
		rar5Member{name: "a.exe", data: []byte(rarLinkPayload)},
		rar5Member{name: filepath.Base(long), linkType: 4, target: "a.exe"},
		rar5Member{name: "copy.mkv", linkType: 5, target: filepath.Base(long)},
	)
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:       src,
		OutputDir:      out,
		FileMode:       xtractr.DefaultFileMode,
		DirMode:        xtractr.DefaultDirMode,
		SkipExtensions: []string{"exe"},
	})
	require.NoError(t, err)
	require.Empty(t, files)
	require.NoFileExists(t, filepath.Join(out, "copy.mkv"))
}

func TestExtractRARHardLinkToSymlinkKeepsLink(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	preexisting := filepath.Join(out, "preexisting.mkv")
	require.NoError(t, os.WriteFile(preexisting, []byte("preexisting payload"), 0o600))

	err := os.Symlink("preexisting.mkv", filepath.Join(out, "probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	require.NoError(t, os.Remove(filepath.Join(out, "probe")))

	src := writeRAR5(t,
		rar5Member{name: "a.lnk", linkType: 1, target: "preexisting.mkv"},
		rar5Member{name: "b.lnk", linkType: 4, target: "a.lnk"},
	)
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, "preexisting payload", readExtracted(t, preexisting))

	link := filepath.Join(out, "a.lnk")
	hard := filepath.Join(out, "b.lnk")
	linkInfo, err := os.Lstat(link)
	require.NoError(t, err)
	hardInfo, err := os.Lstat(hard)
	require.NoError(t, err)
	preInfo, err := os.Lstat(preexisting)
	require.NoError(t, err)

	require.NotZero(t, linkInfo.Mode()&os.ModeSymlink)
	require.False(t, os.SameFile(hardInfo, preInfo), "hard link must not bind the symlink referent")
	require.NotZero(t, hardInfo.Mode()&os.ModeSymlink, "hard link to a symlink must remain a symlink")
	require.Equal(t, "preexisting payload", readExtracted(t, hard))
}

func TestExtractRARUnixModeSymlinkIsRecorded(t *testing.T) {
	t.Parallel()

	out := t.TempDir()

	err := os.Symlink("target.txt", filepath.Join(out, "probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	require.NoError(t, os.Remove(filepath.Join(out, "probe")))

	src := writeRAR5(t,
		rar5Member{name: "target.txt", data: []byte("payload")},
		rar5Member{name: "link.txt", data: []byte("target.txt"), mode: 0o120755},
		rar5Member{name: "hard.txt", linkType: 4, target: "link.txt"},
	)
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Len(t, files, 3)

	link := filepath.Join(out, "link.txt")
	hard := filepath.Join(out, "hard.txt")
	info, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&os.ModeSymlink)

	got, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, "target.txt", got)
	require.Equal(t, "payload", readExtracted(t, hard))
}

func TestExtractRARHardLinkToSymlinkHonorsMaxFiles(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	preexisting := filepath.Join(out, "preexisting.mkv")
	require.NoError(t, os.WriteFile(preexisting, []byte("preexisting payload"), 0o600))

	err := os.Symlink("preexisting.mkv", filepath.Join(out, "probe"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	require.NoError(t, os.Remove(filepath.Join(out, "probe")))

	src := writeRAR5(t,
		rar5Member{name: "a.lnk", linkType: 1, target: "preexisting.mkv"},
		rar5Member{name: "b.lnk", linkType: 4, target: "a.lnk"},
	)
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
		MaxFiles:  2,
	})
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, "preexisting payload", readExtracted(t, filepath.Join(out, "b.lnk")))
}

func TestExtractRARCopyAfterParentSymlinkSwap(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(out, "one"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(out, "two"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(out, "two", "a.mkv"), []byte("preexisting-two"), 0o600))

	err := os.Symlink("one", filepath.Join(out, "alias"))
	if err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}

	src := writeRAR5(t,
		rar5Member{name: "alias/a.mkv", data: []byte(rarLinkPayload)},
		rar5Member{name: "alias", linkType: 1, target: "two"},
		rar5Member{name: "copy.mkv", linkType: 5, target: "alias/a.mkv"},
	)
	_, _, _, err = xtractr.ExtractRAR(&xtractr.XFile{ //nolint:dogsled // the copied payload is checked on disk.
		FilePath:  src,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})
	require.NoError(t, err)
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "one", "a.mkv")))
	require.Equal(t, rarLinkPayload, readExtracted(t, filepath.Join(out, "copy.mkv")))
	require.Equal(t, "preexisting-two", readExtracted(t, filepath.Join(out, "two", "a.mkv")))
}

func TestSkipExtensionRARLinkTarget(t *testing.T) {
	t.Parallel()

	for _, archive := range []string{"hardlink-skip.rar", "filecopy-skip.rar"} {
		t.Run(archive, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
				FilePath:       filepath.Join("test_data", archive),
				OutputDir:      out,
				FileMode:       xtractr.DefaultFileMode,
				DirMode:        xtractr.DefaultDirMode,
				SkipExtensions: []string{"exe"},
			})
			require.NoError(t, err)
			require.Empty(t, files)
			require.NoFileExists(t, filepath.Join(out, "a.exe"))
			require.NoFileExists(t, filepath.Join(out, "b.mkv"))
			require.NoFileExists(t, filepath.Join(out, "c.mkv"))
		})
	}
}

func readExtracted(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(data)
}

// rewriteRAR5LinkTarget copies a fixture, replaces the last occurrence of
// oldTarget, and refreshes every RAR5 header CRC. The fixtures store the
// target after the member name, so the last match is the redirection.
func rewriteRAR5LinkTarget(t *testing.T, archive, oldTarget, newTarget string) string {
	t.Helper()
	require.Len(t, newTarget, len(oldTarget))

	data, err := os.ReadFile(filepath.Join("test_data", archive))
	require.NoError(t, err)

	idx := bytes.LastIndex(data, []byte(oldTarget))
	require.GreaterOrEqual(t, idx, 0)
	copy(data[idx:], newTarget)
	recomputeRAR5HeaderCRCs(t, data)

	dest := filepath.Join(t.TempDir(), "rewritten.rar")
	require.NoError(t, os.WriteFile(dest, data, 0o600)) //nolint:gosec // fixed name in a temp dir.

	return dest
}

func recomputeRAR5HeaderCRCs(t *testing.T, data []byte) {
	t.Helper()

	require.Greater(t, len(data), 8)

	for off := 8; off < len(data); {
		require.GreaterOrEqual(t, len(data)-off, 5)

		size, sizeLen := rar5Uvarint(t, data[off+4:])
		headerStart := off + 4
		headerEnd := headerStart + sizeLen + int(size)
		require.LessOrEqual(t, headerEnd, len(data))

		sum := crc32.ChecksumIEEE(data[headerStart:headerEnd])
		binary.LittleEndian.PutUint32(data[off:], sum)

		body := data[headerStart+sizeLen : headerEnd]
		_, flags, rest := rar5HeaderFlags(t, body)

		var packed uint64
		if flags&0x0002 != 0 {
			packed = rar5HeaderDataSize(t, flags, rest)
		}

		off = headerEnd + int(packed)
	}
}

func rar5HeaderFlags(t *testing.T, body []byte) (uint64, uint64, []byte) {
	t.Helper()

	_, typeLen := rar5Uvarint(t, body)
	flags, flagLen := rar5Uvarint(t, body[typeLen:])

	return 0, flags, body[typeLen+flagLen:]
}

func rar5HeaderDataSize(t *testing.T, flags uint64, rest []byte) uint64 {
	t.Helper()

	off := 0

	if flags&0x0001 != 0 {
		_, n := rar5Uvarint(t, rest)
		off += n
	}

	size, _ := rar5Uvarint(t, rest[off:])

	return size
}

func rar5Uvarint(t *testing.T, data []byte) (uint64, int) {
	t.Helper()

	var value uint64

	for idx, b := range data {
		value |= uint64(b&0x7f) << (7 * idx)
		if b&0x80 == 0 {
			return value, idx + 1
		}

		require.Less(t, idx, 9)
	}

	t.Fatal("truncated rar5 vint")

	return 0, 0
}
