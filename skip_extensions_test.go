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

func TestSkipExtensionBeforeWrite(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{1, 3} {
		dir := t.TempDir()
		archive := filepath.Join(dir, "episode.zip")
		writeZip(t, archive, map[string][]byte{
			"video.mkv.ExE": []byte("placeholder"),
			"episode.srt":   []byte("subtitles"),
		})

		dest := filepath.Join(dir, "video.mkv.ExE")
		require.NoError(t, os.WriteFile(dest, []byte("keep"), 0o600))

		input := &xtractr.XFile{
			FilePath: archive, OutputDir: dir, FileWorkers: workers,
			SkipExtensions: []string{"lnk", ".exe"},
		}
		size, files, err := xtractr.ExtractZIP(input)
		require.NoError(t, err)
		require.Equal(t, uint64(len("subtitles")), size)
		require.Equal(t, []string{filepath.Join(dir, "episode.srt")}, files)
		require.FileExists(t, files[0])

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

func TestSkipExtensionPreservesExistingFile(t *testing.T) {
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
				FilePath: dest + format.suffix, OutputDir: filepath.Dir(dest), SkipExtensions: []string{"txt"},
			})
			require.NoError(t, err)
			data, err := os.ReadFile(dest)
			require.NoError(t, err)
			require.Equal(t, "original", string(data))
			require.Empty(t, files)
		})
	}
}

func TestSkipExtensionWithColon(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"episode.mkv:notes.TXT", "notes.txt:metadata", "notes.txt. :metadata"} {
		src, out := makeNestedFileTar(t, name)
		_, _, err := xtractr.ExtractTar(&xtractr.XFile{
			FilePath: src, OutputDir: out, SkipExtensions: []string{"txt"},
		})
		require.NoError(t, err, name)
		require.NoFileExists(t, filepath.Join(out, name))
	}
}

func TestSkipExtensionInNestedArchive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archive := filepath.Join(dir, "outer.zip")
	writeZip(t, archive, map[string][]byte{
		"inner.zip": zipBytes(t, map[string][]byte{
			"extras/show.mkv.lnk": []byte("placeholder"),
			"extras/show.srt":     []byte("subtitles"),
		}),
	})

	queue := xtractr.NewQueue(&xtractr.Config{Logger: xtractr.NoLogger()})
	defer queue.Stop()

	job := &xtractr.Xtract{
		Filter: xtractr.Filter{Path: dir}, SkipExtensions: []string{"LNK"},
		CBChannel: make(chan *xtractr.Response, 2),
	}
	_, err := queue.Extract(job)
	require.NoError(t, err)
	require.NoError(t, waitExtract(t, job.CBChannel).Error)
	require.FileExists(t, filepath.Join(dir, "extras", "show.srt"))
	require.FileExists(t, archive)
	require.NoFileExists(t, filepath.Join(dir, "extras", "show.mkv.lnk"))
}

func TestSkipExtensionOnlyMatchesFinalExtension(t *testing.T) {
	t.Parallel()
	src, out := makeNestedFileTar(t, "dir.exe/episode.exe.mkv")
	_, _, err := xtractr.ExtractTar(&xtractr.XFile{
		FilePath: src, OutputDir: out, SkipExtensions: []string{"EXE", ""},
	})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(out, "dir.exe", "episode.exe.mkv"))
}

func TestSkipExtensionAllMembers(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{1, 3} {
		dir := t.TempDir()
		archive := filepath.Join(dir, "episode.zip")
		writeZip(t, archive, map[string][]byte{"readme.txt": []byte("placeholder")})
		out := t.TempDir()

		size, files, err := xtractr.ExtractZIP(&xtractr.XFile{
			FilePath: archive, OutputDir: out, FileWorkers: workers, SkipExtensions: []string{"txt"},
		})
		require.NoError(t, err)
		require.Empty(t, files)
		require.Zero(t, size)
		require.NoFileExists(t, filepath.Join(out, "readme.txt"))
	}
}

func TestSkipExtensionInISO(t *testing.T) {
	t.Parallel()

	writer, err := iso9660.NewWriter()

	require.NoError(t, err)
	defer func() { require.NoError(t, writer.Cleanup()) }()

	require.NoError(t, writer.AddFile(strings.NewReader("placeholder"), "TOOLS/SETUP.EXE"))
	require.NoError(t, writer.AddFile(strings.NewReader("keep"), "TOOLS/MOVIE.SRT"))
	file, err := os.Create(filepath.Join(t.TempDir(), "test.iso"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteTo(file, "test"))
	require.NoError(t, file.Close())
	out := t.TempDir()
	_, _, err = xtractr.ExtractISO(&xtractr.XFile{
		FilePath: file.Name(), OutputDir: out, SkipExtensions: []string{"exe"},
	})
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(out, "TOOLS", "SETUP.EXE"))
	require.FileExists(t, filepath.Join(out, "TOOLS", "MOVIE.SRT"))
}

func TestSkipExtensionOnLinks(t *testing.T) {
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
			FilePath: src, OutputDir: out, SkipExtensions: []string{".CMD"},
		})
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(out, "readme.txt"))
		_, err = os.Lstat(filepath.Join(out, member.name))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}

func TestSkipExtensionEmptyQueueKeepsArchive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	archive := filepath.Join(dir, "readme.zip")
	writeZip(t, archive, map[string][]byte{"readme.txt": []byte("keep")})

	queue := xtractr.NewQueue(&xtractr.Config{Logger: xtractr.NoLogger()})
	defer queue.Stop()

	job := &xtractr.Xtract{
		Filter: xtractr.Filter{Path: dir}, SkipExtensions: []string{"txt"},
		CBChannel: make(chan *xtractr.Response, 2), DeleteOrig: true, LogFile: true,
	}
	_, err := queue.Extract(job)
	require.NoError(t, err)

	resp := waitExtract(t, job.CBChannel)
	require.NoError(t, resp.Error)
	require.Empty(t, resp.NewFiles)
	require.Zero(t, resp.Size)
	require.FileExists(t, archive)
}

func TestSkipExtensionRAR(t *testing.T) {
	t.Parallel()
	out := t.TempDir()
	size, files, _, err := xtractr.ExtractRAR(&xtractr.XFile{
		FilePath: testFile, OutputDir: out, Passwords: []string{"some_password"}, SkipExtensions: []string{".GO"},
	})
	require.NoError(t, err)
	require.Empty(t, files)
	require.Zero(t, size)
	require.NoFileExists(t, filepath.Join(out, "doc.go"))
}

func TestSkipExtensionCPIO(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "files.cpio")
	require.NoError(t, writeCPIO(src, []cpioEntry{
		{name: "skip.txt", body: []byte("one")},
		{name: "link.txt", symlink: true, target: "keep.srt"},
		{name: "keep.srt", body: []byte("two")},
	}))
	out := t.TempDir()
	_, files, err := xtractr.ExtractCPIO(&xtractr.XFile{
		FilePath: src, OutputDir: out, SkipExtensions: []string{"txt"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(out, "keep.srt")}, files)
	require.Equal(t, "two", readFile(t, files[0]))
	require.NoFileExists(t, filepath.Join(out, "skip.txt"))
}

func TestSkipExtensionASAR(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "files.asar")
	writeASAR(t, src, map[string]any{"files": map[string]any{
		"skip.txt": packedASAR("0", 3, nil),
		"keep.srt": packedASAR("3", 3, nil),
		"link.txt": map[string]any{"link": "keep.srt"},
	}}, []byte("onetwo"))

	for _, workers := range []int{1, 3} {
		out := t.TempDir()
		_, files, _, err := xtractr.ExtractASAR(&xtractr.XFile{
			FilePath: src, OutputDir: out, SkipExtensions: []string{"TXT"}, FileWorkers: workers,
		})
		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join(out, "keep.srt")}, files)
		require.Equal(t, "two", readFile(t, files[0]))
		require.NoFileExists(t, filepath.Join(out, "skip.txt"))
	}
}

func TestSkipExtension7z(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{1, 3} {
		out := t.TempDir()
		size, files, _, err := xtractr.Extract7z(&xtractr.XFile{
			FilePath:  filepath.Join("test_data", "symlink.7z"),
			OutputDir: out, FileWorkers: workers, SkipExtensions: []string{"txt"},
		})
		require.NoError(t, err)
		require.Empty(t, files)
		require.Zero(t, size)
		require.NoFileExists(t, filepath.Join(out, "target.txt"))
		_, err = os.Lstat(filepath.Join(out, "link.txt"))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}

func TestSkipExtensionCueOutputs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cue := filepath.Join(dir, "album.cue")
	generateTestFLACWithCover(t, filepath.Join(dir, "album.flac"), testSampleRate*2)

	content := "FILE \"album.flac\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"Song\"\n    INDEX 01 00:00:00\n"
	require.NoError(t, os.WriteFile(cue, []byte(content), 0o600))

	for _, exts := range [][]string{{"flac", "cue"}, {"png", "cue"}} {
		out := t.TempDir()
		_, files, _, err := xtractr.ExtractCUE(&xtractr.XFile{
			FilePath: cue, OutputDir: out, SkipExtensions: exts,
		})
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.FileExists(t, files[0])
		require.NotEqual(t, "."+exts[0], filepath.Ext(files[0]))
		require.NoFileExists(t, filepath.Join(out, "album.cue"))
	}
}
