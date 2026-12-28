package xtractr_test

import (
	"bytes"
	"compress/zlib"
	"os"
	"path/filepath"
	"runtime"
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

	names := []string{"episode.mkv:notes.TXT", "notes.txt:metadata", "notes.txt. :metadata", "Site.com: Movie.mkv"}
	for _, name := range names {
		src, out := makeNestedFileTar(t, name)
		_, _, err := xtractr.ExtractTar(&xtractr.XFile{
			FilePath: src, OutputDir: out, SkipExtensions: []string{"txt", "com"},
		})
		require.NoError(t, err, name)

		if runtime.GOOS == "windows" || name == "episode.mkv:notes.TXT" {
			require.NoFileExists(t, filepath.Join(out, name))
		} else {
			require.FileExists(t, filepath.Join(out, name))
		}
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
	resp := waitExtract(t, job.CBChannel)
	require.NoError(t, resp.Error)
	require.Len(t, resp.Skipped, 1)
	require.Equal(t, "inner.zip", filepath.Base(resp.Skipped[0].Archive))
	require.Equal(t, filepath.Join("extras", "show.mkv.lnk"), resp.Skipped[0].Path)
	require.Empty(t, resp.Retained)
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

	require.NoError(t, writer.AddFile(strings.NewReader("placeholder"), "tools/setup.exe"))
	require.NoError(t, writer.AddFile(strings.NewReader("keep"), "tools/movie.srt"))
	file, err := os.Create(filepath.Join(t.TempDir(), "test.iso"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteTo(file, "test"))
	require.NoError(t, file.Close())
	out := t.TempDir()
	_, files, err := xtractr.ExtractISO(&xtractr.XFile{
		FilePath: file.Name(), OutputDir: out, SkipExtensions: []string{"EXE"},
	})
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(out, "tools", "setup.exe"))
	require.Equal(t, []string{filepath.Join(out, "tools", "movie.srt")}, files)
	require.Equal(t, "keep", readFile(t, files[0]))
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

func filteredQueue(t *testing.T, dir string, job *xtractr.Xtract) *xtractr.Response {
	t.Helper()

	queue := xtractr.NewQueue(&xtractr.Config{Logger: xtractr.NoLogger()})
	defer queue.Stop()

	job.Path = dir
	job.CBChannel = make(chan *xtractr.Response, 2)
	_, err := queue.Extract(job)
	require.NoError(t, err)

	resp := waitExtract(t, job.CBChannel)
	require.NoError(t, resp.Error)

	return resp
}

func TestSkipExtensionDeletePerArchive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tools := filepath.Join(dir, "tools.zip")
	movie := filepath.Join(dir, "movie.zip")
	mixed := filepath.Join(dir, "mixed.zip")

	writeZip(t, tools, map[string][]byte{"Show/": nil, "Show/setup.exe": []byte("skipped")})
	writeZip(t, movie, map[string][]byte{"movie.mkv": []byte("movie")})
	writeZip(t, mixed, map[string][]byte{"watch.exe": []byte("skipped"), "empty.srt": nil})

	resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"exe"}, DeleteOrig: true, LogFile: true})
	require.ElementsMatch(t, []xtractr.SkippedFile{
		{Archive: tools, Path: filepath.Join("Show", "setup.exe")},
		{Archive: mixed, Path: "watch.exe"},
	}, resp.Skipped)
	require.Equal(t, []string{tools}, resp.Retained)
	require.FileExists(t, tools)
	require.NoFileExists(t, movie)
	require.NoFileExists(t, mixed)
	require.FileExists(t, filepath.Join(dir, "movie.mkv"))
	require.FileExists(t, filepath.Join(dir, "empty.srt"))
}

func TestSkipExtensionNestedDelete(t *testing.T) {
	t.Parallel()

	for _, temp := range []bool{true, false} {
		dir := t.TempDir()
		outer := filepath.Join(dir, "outer.zip")
		other := filepath.Join(dir, "other.zip")

		writeZip(t, outer, map[string][]byte{"inner.zip": zipBytes(t, map[string][]byte{"setup.exe": []byte("skip")})})
		writeZip(t, other, map[string][]byte{"movie.zip": zipBytes(t, map[string][]byte{"movie.mkv": []byte("keep")})})

		resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"exe"}, DeleteOrig: true, TempFolder: temp})
		require.Len(t, resp.Skipped, 1)
		require.Equal(t, "inner.zip", filepath.Base(resp.Skipped[0].Archive))
		require.ElementsMatch(t, []string{outer, resp.Skipped[0].Archive}, resp.Retained)
		require.FileExists(t, outer)
		require.NoFileExists(t, other)

		out := dir
		if temp {
			out = resp.Output
		}

		require.FileExists(t, filepath.Join(out, "inner.zip"))
		require.NoFileExists(t, filepath.Join(out, "movie.zip"))
		require.FileExists(t, filepath.Join(out, "movie.mkv"))
	}
}

func TestSkipExtensionCueDelete(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cue, audio := filepath.Join(dir, "album.cue"), filepath.Join(dir, "album.flac")
	generateTestFLAC(t, audio, testSampleRate*2)

	content := "FILE \"album.flac\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"Song\"\n    INDEX 01 00:00:00\n"
	require.NoError(t, os.WriteFile(cue, []byte(content), 0o600))

	resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"flac"}, DeleteOrig: true, LogFile: true})
	require.ElementsMatch(t, []string{cue, audio}, resp.Retained)
	require.Len(t, resp.Skipped, 1)
	require.Equal(t, cue, resp.Skipped[0].Archive)
	require.Empty(t, resp.NewFiles)
	require.Empty(t, resp.Refused)
	require.FileExists(t, audio)
	require.FileExists(t, cue)

	// Moving tracks back beside their original CUE needs no duplicate sheet.
	resp = filteredQueue(t, dir, &xtractr.Xtract{})
	require.Empty(t, resp.Refused)
	require.Len(t, resp.NewFiles, 1)
	require.FileExists(t, resp.NewFiles[0])
	require.FileExists(t, cue)
}

func TestSkipExtensionCueDeleteWithCover(t *testing.T) {
	t.Parallel()

	// Unpackerr defers deletion and relies on the same Retained list.
	for _, deleteOrig := range []bool{true, false} {
		dir := t.TempDir()
		cue, audio := filepath.Join(dir, "album.cue"), filepath.Join(dir, "album.flac")
		generateTestFLACWithCover(t, audio, testSampleRate*2)

		content := "FILE \"album.flac\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"Song\"\n    INDEX 01 00:00:00\n"
		require.NoError(t, os.WriteFile(cue, []byte(content), 0o600))

		resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"flac"}, DeleteOrig: deleteOrig})
		require.Equal(t, []string{filepath.Join(dir, "cover.png")}, resp.NewFiles)
		require.Len(t, resp.Skipped, 1)

		cover, err := os.ReadFile(filepath.Join(dir, "cover.png"))
		require.NoError(t, err)
		require.Equal(t, minimalPNG(t), cover)
		require.FileExists(t, audio)
		require.FileExists(t, cue)
		require.ElementsMatch(t, []string{cue, audio}, resp.Retained)
		require.Empty(t, resp.Refused)
	}
}

func TestSkipExtensionTarHardLinkTarget(t *testing.T) {
	t.Parallel()

	for _, forward := range []bool{false, true} {
		dir := t.TempDir()
		src := filepath.Join(dir, "sample.tar")

		members := []tarMember{
			{name: "a.exe"},
			{name: "movie.mkv", link: "a.exe", hard: true},
			{name: "copy.mkv", link: "movie.mkv", hard: true},
		}
		if forward {
			members[0], members[1] = members[1], members[0]
		}

		require.NoError(t, writeTarMembers(src, false, members))

		resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"exe"}, DeleteOrig: true})
		require.ElementsMatch(t, []xtractr.SkippedFile{
			{Archive: src, Path: "a.exe"}, {Archive: src, Path: "movie.mkv"}, {Archive: src, Path: "copy.mkv"},
		}, resp.Skipped)
		require.FileExists(t, src)

		for _, name := range []string{"movie.mkv", "copy.mkv"} {
			_, err := os.Lstat(filepath.Join(dir, name))
			require.ErrorIs(t, err, os.ErrNotExist)
		}
	}
}

func TestSkipExtensionMixedVolumes(t *testing.T) {
	t.Parallel()

	for _, archive := range []string{"multivol.part1.rar", "multivol.7z.001"} {
		for _, workers := range []int{1, 3} {
			dir := t.TempDir()
			_, files, _, err := xtractr.ExtractFile(&xtractr.XFile{
				FilePath: filepath.Join("test_data", archive), OutputDir: dir,
				FileWorkers: workers, SkipExtensions: []string{"bin"},
			})
			require.NoError(t, err, archive)
			require.Contains(t, files, filepath.Join(dir, "readme.txt"))
			require.FileExists(t, filepath.Join(dir, "readme.txt"))
			require.NoFileExists(t, filepath.Join(dir, "file3.bin"))
		}
	}
}

func TestSkipExtensionZIPValidatesPath(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{1, 3} {
		archive := filepath.Join(t.TempDir(), "bad.zip")
		writeZip(t, archive, map[string][]byte{"../../evil.exe": []byte("invalid")})
		_, _, err := xtractr.ExtractZIP(&xtractr.XFile{
			FilePath: archive, OutputDir: t.TempDir(), FileWorkers: workers, SkipExtensions: []string{"exe"},
		})
		require.ErrorIs(t, err, xtractr.ErrInvalidPath)
	}
}

func TestSkipExtensionRetainsVolumesWithPasswords(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{"multivol.part*.rar", "multivol.7z.*"} {
		dir := t.TempDir()
		fixtures, err := filepath.Glob(filepath.Join("test_data", pattern))
		require.NoError(t, err)
		require.NotEmpty(t, fixtures)

		root, err := os.OpenRoot(dir)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, root.Close()) })

		var volumes []string

		for _, fixture := range fixtures {
			data, err := os.ReadFile(fixture)
			require.NoError(t, err)

			name := filepath.Base(fixture)
			require.NoError(t, root.WriteFile(name, data, 0o600))
			volumes = append(volumes, filepath.Join(dir, name))
		}

		// A configured password list runs each attempt on a copy of XFile.
		resp := filteredQueue(t, dir, &xtractr.Xtract{
			SkipExtensions: []string{"txt", "bin"}, DeleteOrig: true, Passwords: []string{"unused"},
		})
		require.NotEmpty(t, resp.Skipped, pattern)
		require.ElementsMatch(t, volumes, resp.Retained)

		for _, path := range volumes {
			require.FileExists(t, path)
		}
	}
}

func TestSkipExtensionRelativeNestedSource(t *testing.T) {
	t.Parallel()

	cwd, err := os.Getwd()
	require.NoError(t, err)
	dir, err := filepath.Rel(cwd, t.TempDir())
	require.NoError(t, err)

	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, map[string][]byte{"inner.zip": zipBytes(t, map[string][]byte{"setup.exe": []byte("skip")})})

	resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"exe"}, DeleteOrig: true})
	require.Contains(t, resp.Retained, outer)
	require.FileExists(t, outer)
	require.FileExists(t, filepath.Join(dir, "inner.zip"))
}

func TestSkipExtensionNestedWithPayloadAndLog(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	outer := filepath.Join(dir, "outer.zip")
	writeZip(t, outer, map[string][]byte{
		"inner.zip": zipBytes(t, map[string][]byte{"setup.exe": []byte("skip")}),
		"movie.mkv": []byte("movie"),
	})

	resp := filteredQueue(t, dir, &xtractr.Xtract{SkipExtensions: []string{"exe"}, DeleteOrig: true, LogFile: true})
	require.FileExists(t, outer)
	require.FileExists(t, filepath.Join(dir, "movie.mkv"))
	require.FileExists(t, filepath.Join(dir, "inner.zip"))
	require.Contains(t, resp.NewFiles, filepath.Join(dir, xtractr.DefaultSuffix+"."+filepath.Base(dir)+".txt"))
}

func TestCueSheetFollowsTracksToDifferentDestination(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dir := filepath.Join(root, "Album.zip")
	require.NoError(t, os.Mkdir(dir, 0o750))
	generateTestFLAC(t, filepath.Join(dir, "album.flac"), testSampleRate*2)

	content := "FILE \"album.flac\" WAVE\n  TRACK 01 AUDIO\n    TITLE \"Song\"\n    INDEX 01 00:00:00\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "album.cue"), []byte(content), 0o600))
	resp := filteredQueue(t, dir, &xtractr.Xtract{})
	require.Empty(t, resp.Refused)
	require.FileExists(t, filepath.Join(root, "Album", "album.cue"))
}
