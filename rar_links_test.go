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
			packed, _, _ = rar5HeaderDataSize(t, flags, rest)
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

func rar5HeaderDataSize(t *testing.T, flags uint64, rest []byte) (uint64, int, []byte) {
	t.Helper()

	off := 0

	if flags&0x0001 != 0 {
		_, n := rar5Uvarint(t, rest)
		off += n
	}

	size, n := rar5Uvarint(t, rest[off:])

	return size, off + n, rest[off+n:]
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
