package xtractr_test

import (
	"bytes"
	"compress/zlib"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Unpackerr/iso9660"
	"github.com/stretchr/testify/require"
	"golift.io/xtractr"
)

func TestBlockedExtensionBeforeWrite(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{1, 3} {
		dir := t.TempDir()
		archive := filepath.Join(dir, "episode.zip")
		writeZip(t, archive, map[string][]byte{"video.mkv.ExE": []byte("placeholder")})

		dest := filepath.Join(dir, "video.mkv.ExE")
		require.NoError(t, os.WriteFile(dest, []byte("keep"), 0o600))

		input := &xtractr.XFile{
			FilePath: archive, OutputDir: dir, FileWorkers: workers,
			BlockedExtensions: []string{"lnk", ".exe"},
		}
		_, _, err := xtractr.ExtractZIP(input)
		require.ErrorIs(t, err, xtractr.ErrBlockedExtension)
		require.True(t, xtractr.IsLimitError(err))
		data, err := os.ReadFile(dest)
		require.NoError(t, err)
		require.Equal(t, "keep", string(data))

		input = &xtractr.XFile{FilePath: archive, OutputDir: dir, FileWorkers: workers}
		_, _, err = xtractr.ExtractZIP(input)
		require.NoError(t, err)
		data, err = os.ReadFile(dest)
		require.NoError(t, err)
		require.Equal(t, "placeholder", string(data))
	}
}

func TestBlockedExtensionPreservesExistingFile(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	writer := zlib.NewWriter(&buf)
	_, err := writer.Write([]byte("replacement"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	for _, format := range []struct {
		suffix  string
		data    []byte
		extract func(*xtractr.XFile) (uint64, []string, error)
	}{
		{".gz", makeGzipData(t, "replacement"), xtractr.ExtractGzip},
		{".zlib", buf.Bytes(), xtractr.ExtractZlib},
	} {
		t.Run(format.suffix, func(t *testing.T) {
			t.Parallel()

			dest := filepath.Join(t.TempDir(), "notes.txt")
			require.NoError(t, os.WriteFile(dest, []byte("original"), 0o600))
			require.NoError(t, os.WriteFile(dest+format.suffix, format.data, 0o600))

			_, files, err := format.extract(&xtractr.XFile{
				FilePath: dest + format.suffix, OutputDir: filepath.Dir(dest), BlockedExtensions: []string{"txt"},
			})
			require.ErrorIs(t, err, xtractr.ErrBlockedExtension)
			data, err := os.ReadFile(dest)
			require.NoError(t, err)
			require.Equal(t, "original", string(data))
			require.Empty(t, files)
		})
	}
}

func TestBlockedExtensionWithColon(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"episode.mkv:notes.TXT", "notes.txt:metadata", "notes.txt. :metadata"} {
		src, out := makeNestedFileTar(t, name)
		_, _, err := xtractr.ExtractTar(&xtractr.XFile{
			FilePath: src, OutputDir: out, BlockedExtensions: []string{"txt"},
		})
		require.ErrorIs(t, err, xtractr.ErrBlockedExtension, name)
		require.NoFileExists(t, filepath.Join(out, name))
	}
}

func TestBlockedExtensionInNestedArchive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archive := filepath.Join(dir, "outer.zip")
	writeZip(t, archive, map[string][]byte{
		"inner.zip": zipBytes(t, map[string][]byte{"extras/show.mkv.lnk": []byte("placeholder")}),
	})

	queue := xtractr.NewQueue(&xtractr.Config{Logger: xtractr.NoLogger()})
	defer queue.Stop()

	job := &xtractr.Xtract{
		Filter: xtractr.Filter{Path: dir}, BlockedExtensions: []string{"LNK"},
		CBChannel: make(chan *xtractr.Response, 2), DeleteOrig: true,
	}
	_, err := queue.Extract(job)
	require.NoError(t, err)
	require.ErrorIs(t, waitExtract(t, job.CBChannel).Error, xtractr.ErrBlockedExtension)
	require.FileExists(t, archive)
	require.NoFileExists(t, filepath.Join(dir, "extras", "show.mkv.lnk"))
}

func TestBlockedExtensionOnlyMatchesFinalExtension(t *testing.T) {
	t.Parallel()
	src, out := makeNestedFileTar(t, "dir.exe/episode.exe.mkv")
	_, _, err := xtractr.ExtractTar(&xtractr.XFile{
		FilePath: src, OutputDir: out, BlockedExtensions: []string{"EXE", ""},
	})
	require.NoError(t, err)
}

func TestBlockedExtensionInISO(t *testing.T) {
	t.Parallel()

	writer, err := iso9660.NewWriter()

	require.NoError(t, err)
	defer func() { require.NoError(t, writer.Cleanup()) }()

	require.NoError(t, writer.AddFile(strings.NewReader("placeholder"), "TOOLS/SETUP.EXE"))
	file, err := os.Create(filepath.Join(t.TempDir(), "test.iso"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteTo(file, "test"))
	require.NoError(t, file.Close())
	out := t.TempDir()
	_, _, err = xtractr.ExtractISO(&xtractr.XFile{
		FilePath: file.Name(), OutputDir: out, BlockedExtensions: []string{"exe"},
	})
	require.ErrorIs(t, err, xtractr.ErrBlockedExtension)
	require.NoFileExists(t, filepath.Join(out, "TOOLS", "SETUP.EXE"))
}

func TestBlockedExtensionOnLinks(t *testing.T) {
	t.Parallel()

	for _, member := range []tarMember{
		{name: "watch.cmd", link: "readme.txt", hard: true},
		{name: "watch.cmd", link: "readme.txt"},
		{name: "notes.txt:watch.cmd", link: "readme.txt", hard: true},
		{name: "notes.txt:watch.cmd", link: "readme.txt"},
	} {
		src := filepath.Join(t.TempDir(), "sample.tar")
		require.NoError(t, writeTarMembers(src, false, []tarMember{
			{name: "readme.txt"}, member,
		}))
		out := t.TempDir()
		_, _, err := xtractr.ExtractTar(&xtractr.XFile{
			FilePath: src, OutputDir: out, BlockedExtensions: []string{".CMD"},
		})
		require.ErrorIs(t, err, xtractr.ErrBlockedExtension)
		require.NoFileExists(t, filepath.Join(out, member.name))
	}
}
