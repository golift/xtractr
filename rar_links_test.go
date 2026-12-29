package xtractr_test

import (
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwaples/rardecode/v2"
	"github.com/stretchr/testify/require"
	"golift.io/xtractr"
)

const (
	rarLinkPayload = "the movie data"
	rar5MemberTime = 1262304000 // 2010, so a folder that takes a member's time shows it.
)

// rarLinkTypes are the two RAR5 members that name an earlier one for their data.
var rarLinkTypes = map[string]byte{ //nolint:gochecknoglobals // test table.
	"hard link": rardecode.LinkTypeHardLink,
	"file copy": rardecode.LinkTypeFileCopy,
}

type rar5Member struct {
	name     string
	data     string
	linkType byte
	target   string
}

// TestExtractRARLinks extracts archives made with rar -oh and rar -oi:1.
func TestExtractRARLinks(t *testing.T) {
	t.Parallel()

	for archive, second := range map[string]string{"hardlink.rar": "b.mkv", "filecopy.rar": "c.mkv"} {
		t.Run(archive, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			files, err := extractRARLinks(filepath.Join("test_data", archive), out)
			require.NoError(t, err)
			require.Equal(t, []string{filepath.Join(out, "a.mkv"), filepath.Join(out, second)}, files)
			requireFile(t, rarLinkPayload, out, "a.mkv")
			requireFile(t, rarLinkPayload, out, second)
			require.Equal(t, archive == "hardlink.rar", sameFile(t, out, "a.mkv", second))
		})
	}
}

// TestExtractRARLinkBadTarget checks that a link with no extracted source is an
// error, and that a file already in the output folder is not used in its place.
func TestExtractRARLinkBadTarget(t *testing.T) {
	t.Parallel()

	for name, linkType := range rarLinkTypes {
		for target, want := range map[string]error{
			"":          xtractr.ErrLinkTarget,
			"old.mkv":   xtractr.ErrLinkTarget,
			"later.mkv": xtractr.ErrLinkTarget,
			"a.lnk":     xtractr.ErrLinkTarget, // Only regular files are a source.
			"../a.mkv":  xtractr.ErrInvalidPath,
		} {
			t.Run(name+" "+target, func(t *testing.T) {
				t.Parallel()

				out := t.TempDir()
				skipWithoutSymlinks(t)
				require.NoError(t, os.WriteFile(filepath.Join(out, "old.mkv"), []byte("old"), 0o600))

				_, err := extractRARLinks(writeRAR5(t,
					rar5Member{name: "a.lnk", linkType: rardecode.LinkTypeUnixSymlink, target: "old.mkv"},
					rar5Member{name: "b.mkv", linkType: linkType, target: target},
					rar5Member{name: "later.mkv", data: rarLinkPayload},
				), out)
				require.ErrorIs(t, err, want)
				require.NoFileExists(t, filepath.Join(out, "b.mkv"))
				requireFile(t, "old", out, "old.mkv")
			})
		}
	}
}

// TestExtractRARLinkSwappedParent replaces the folder link the source was
// written through. The name then finds a file this archive did not write.
func TestExtractRARLinkSwappedParent(t *testing.T) {
	t.Parallel()
	skipWithoutSymlinks(t)

	for name, linkType := range rarLinkTypes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(out, "one"), 0o750))
			require.NoError(t, os.Mkdir(filepath.Join(out, "two"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(out, "two", "a.mkv"), []byte("old"), 0o600))
			require.NoError(t, os.Symlink("one", filepath.Join(out, "alias")))

			_, err := extractRARLinks(writeRAR5(t,
				rar5Member{name: "alias/a.mkv", data: rarLinkPayload},
				rar5Member{name: "alias", linkType: rardecode.LinkTypeUnixSymlink, target: "two"},
				rar5Member{name: "b.mkv", linkType: linkType, target: "alias/a.mkv"},
			), out)
			require.ErrorIs(t, err, xtractr.ErrLinkTarget)
			require.NoFileExists(t, filepath.Join(out, "b.mkv"))
			requireFile(t, "old", out, "two", "a.mkv")
		})
	}
}

// TestExtractRARLinkOntoSource names the source again, directly and through a
// folder link. The source must survive.
func TestExtractRARLinkOntoSource(t *testing.T) {
	t.Parallel()
	skipWithoutSymlinks(t)

	for name, linkType := range rarLinkTypes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(out, "real"), 0o750))
			require.NoError(t, os.Symlink("real", filepath.Join(out, "alias")))

			_, err := extractRARLinks(writeRAR5(t,
				rar5Member{name: "real/a.mkv", data: rarLinkPayload},
				rar5Member{name: "real/a.mkv", linkType: linkType, target: "real/a.mkv"},
				rar5Member{name: "alias/a.mkv", linkType: linkType, target: "real/a.mkv"},
			), out)
			require.NoError(t, err)
			requireFile(t, rarLinkPayload, out, "real", "a.mkv")
		})
	}
}

// TestExtractRARCopyReplacesHardLink extracts over names that already share a
// file. Writing the copy through the old name would change the other one.
func TestExtractRARCopyReplacesHardLink(t *testing.T) {
	t.Parallel()

	for _, other := range []string{"a.mkv", "other.mkv"} {
		t.Run(other, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(out, other), []byte("old"), 0o600))
			require.NoError(t, os.Link(filepath.Join(out, other), filepath.Join(out, "c.mkv")))

			_, err := extractRARLinks(filepath.Join("test_data", "filecopy.rar"), out)
			require.NoError(t, err)
			requireFile(t, rarLinkPayload, out, "a.mkv")
			requireFile(t, rarLinkPayload, out, "c.mkv")
			require.False(t, sameFile(t, out, other, "c.mkv"))

			if other != "a.mkv" {
				requireFile(t, "old", out, other)
			}
		})
	}
}

// TestExtractRARLinkSourceReplaced replaces the first name of a hard-linked
// file. The second name still has the data, so it is still a source.
func TestExtractRARLinkSourceReplaced(t *testing.T) {
	t.Parallel()

	for name, linkType := range rarLinkTypes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			_, err := extractRARLinks(writeRAR5(t,
				rar5Member{name: "a.mkv", data: rarLinkPayload},
				rar5Member{name: "b.mkv", linkType: rardecode.LinkTypeHardLink, target: "a.mkv"},
				rar5Member{name: "other.mkv", data: "other"},
				rar5Member{name: "a.mkv", linkType: rardecode.LinkTypeFileCopy, target: "other.mkv"},
				rar5Member{name: "c.mkv", linkType: linkType, target: "b.mkv"},
			), out)
			require.NoError(t, err)
			requireFile(t, "other", out, "a.mkv")
			requireFile(t, rarLinkPayload, out, "b.mkv")
			requireFile(t, rarLinkPayload, out, "c.mkv")
		})
	}
}

// TestExtractRARLinkEscapedParent keeps a link out of a folder that leads
// outside the output folder.
func TestExtractRARLinkEscapedParent(t *testing.T) {
	t.Parallel()
	skipWithoutSymlinks(t)

	for name, linkType := range rarLinkTypes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, outside := t.TempDir(), t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(outside, "b.mkv"), []byte("old"), 0o600))
			require.NoError(t, os.Symlink(outside, filepath.Join(out, "sub")))

			_, err := extractRARLinks(writeRAR5(t,
				rar5Member{name: "a.mkv", data: rarLinkPayload},
				rar5Member{name: "sub/b.mkv", linkType: linkType, target: "a.mkv"},
			), out)
			require.ErrorIs(t, err, xtractr.ErrInvalidPath)
			requireFile(t, "old", outside, "b.mkv")
		})
	}
}

// TestExtractRARLinkEscapedSameFile rejects the same folder when the file there
// is already a hard link to the source, so there is nothing to write.
func TestExtractRARLinkEscapedSameFile(t *testing.T) {
	t.Parallel()
	skipWithoutSymlinks(t)

	out, outside := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(out, "a.mkv"), []byte("old"), 0o600))
	require.NoError(t, os.Link(filepath.Join(out, "a.mkv"), filepath.Join(outside, "b.mkv")))
	require.NoError(t, os.Symlink(outside, filepath.Join(out, "sub")))

	_, err := extractRARLinks(writeRAR5(t,
		rar5Member{name: "a.mkv", data: rarLinkPayload},
		rar5Member{name: "sub/b.mkv", linkType: rardecode.LinkTypeHardLink, target: "a.mkv"},
	), out)
	require.ErrorIs(t, err, xtractr.ErrInvalidPath)
}

// TestExtractRARLinkLongNames uses names the filesystem rejects. The source is
// found under its shortened name. The link that cannot be made is a copy.
func TestExtractRARLinkLongNames(t *testing.T) {
	t.Parallel()

	out := t.TempDir()
	long, longLink := strings.Repeat("n", 300)+".mkv", strings.Repeat("k", 300)+".mkv"

	_, err := os.Lstat(filepath.Join(out, long))
	if !xtractr.IsErrNameTooLong(err) {
		t.Skipf("filesystem accepted a 300-byte filename (got %v)", err)
	}

	files, err := extractRARLinks(writeRAR5(t,
		rar5Member{name: long, data: rarLinkPayload},
		rar5Member{name: "b.mkv", linkType: rardecode.LinkTypeHardLink, target: long},
		rar5Member{name: longLink, linkType: rardecode.LinkTypeHardLink, target: long},
		rar5Member{name: "c.mkv", linkType: rardecode.LinkTypeFileCopy, target: longLink},
	), out)
	require.NoError(t, err)
	require.Len(t, files, 4)

	for _, path := range files {
		requireFile(t, rarLinkPayload, path)
	}
}

// TestExtractRARLinkParentTime checks that a folder with no entry of its own
// does not get the link's time.
func TestExtractRARLinkParentTime(t *testing.T) {
	t.Parallel()

	for name, linkType := range rarLinkTypes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			_, err := extractRARLinks(writeRAR5(t,
				rar5Member{name: "a.mkv", data: rarLinkPayload},
				rar5Member{name: "sub/b.mkv", linkType: linkType, target: "a.mkv"},
			), out)
			require.NoError(t, err)
			requireFile(t, rarLinkPayload, out, "sub", "b.mkv")

			info, err := os.Stat(filepath.Join(out, "sub"))
			require.NoError(t, err)
			require.WithinDuration(t, time.Now(), info.ModTime(), time.Hour)
		})
	}
}

// TestSkipExtensionRARLinks skips links to a skipped member, and links to those.
// A later member with the skipped name is a source again.
func TestSkipExtensionRARLinks(t *testing.T) {
	t.Parallel()

	for name, linkType := range rarLinkTypes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out := t.TempDir()
			_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
				FilePath: writeRAR5(t,
					rar5Member{name: "a.exe", data: "skipped"},
					rar5Member{name: "b.mkv", linkType: linkType, target: "a.exe"},
					rar5Member{name: "c.mkv", linkType: linkType, target: "b.mkv"},
					rar5Member{name: "b.mkv", data: rarLinkPayload},
					rar5Member{name: "d.mkv", linkType: linkType, target: "b.mkv"},
				),
				OutputDir:      out,
				FileMode:       xtractr.DefaultFileMode,
				DirMode:        xtractr.DefaultDirMode,
				SkipExtensions: []string{"exe"},
			})
			require.NoError(t, err)
			require.Equal(t, []string{filepath.Join(out, "b.mkv"), filepath.Join(out, "d.mkv")}, files)
			require.NoFileExists(t, filepath.Join(out, "c.mkv"))
			requireFile(t, rarLinkPayload, out, "d.mkv")
		})
	}
}

func extractRARLinks(archive, out string) ([]string, error) {
	_, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath:  archive,
		OutputDir: out,
		FileMode:  xtractr.DefaultFileMode,
		DirMode:   xtractr.DefaultDirMode,
	})

	return files, err //nolint:wrapcheck // the tests check this error.
}

func requireFile(t *testing.T, want string, path ...string) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(path...))
	require.NoError(t, err)
	require.Equal(t, want, string(data))
}

func sameFile(t *testing.T, dir, first, second string) bool {
	t.Helper()

	one, err := os.Lstat(filepath.Join(dir, first))
	require.NoError(t, err)
	two, err := os.Lstat(filepath.Join(dir, second))
	require.NoError(t, err)

	return os.SameFile(one, two)
}

// writeRAR5 writes a stored RAR5 archive, for member orders rar does not make.
func writeRAR5(t *testing.T, members ...rar5Member) string {
	t.Helper()

	out := []byte("Rar!\x1a\x07\x01\x00")
	out = append(out, rar5Block([]byte{1, 0, 0})...) // main header

	for _, member := range members {
		out = append(out, rar5Block(rar5FileHeader(member))...)
		out = append(out, member.data...)
	}

	out = append(out, rar5Block([]byte{5, 0, 0})...) // end header
	path := filepath.Join(t.TempDir(), "built.rar")
	require.NoError(t, os.WriteFile(path, out, 0o600))

	return path
}

// rar5Block puts the size and CRC in front of a header.
func rar5Block(body []byte) []byte {
	block := append(binary.AppendUvarint(nil, uint64(len(body))), body...)

	return append(binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(block)), block...)
}

func rar5FileHeader(member rar5Member) []byte {
	var extra []byte

	if member.linkType != rardecode.LinkTypeNone {
		record := []byte{5, member.linkType, 0} // redirection record, type, flags
		record = binary.AppendUvarint(record, uint64(len(member.target)))
		record = append(record, member.target...)
		extra = append(binary.AppendUvarint(nil, uint64(len(record))), record...)
	}

	size := uint64(len(member.data))
	body := []byte{2, 3} // file header, with extra and data sizes
	body = binary.AppendUvarint(body, uint64(len(extra)))
	body = binary.AppendUvarint(body, size)
	body = append(body, 2) // file flags: has a time
	body = binary.AppendUvarint(body, size)
	body = binary.AppendUvarint(body, 0o644)
	body = binary.LittleEndian.AppendUint32(body, rar5MemberTime)
	body = append(body, 0, 1) // stored, made on Unix
	body = binary.AppendUvarint(body, uint64(len(member.name)))
	body = append(body, member.name...)

	return append(body, extra...)
}
