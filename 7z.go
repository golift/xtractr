package xtractr

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
)

const (
	// sevenZipStartLen is the 7z start header. Its CRC covers the 20 bytes after it.
	sevenZipStartLen = 32
	sevenZipSig      = "7z\xbc\xaf\x27\x1c"
)

// Extract7z extracts a 7zip archive.
// Volumes: https://github.com/bodgit/sevenzip/issues/54
func Extract7z(xFile *XFile) (size uint64, filesList, archiveList []string, err error) {
	err = sevenZipMissing(xFile.FilePath)
	if err != nil {
		return 0, nil, nil, err
	}

	if len(xFile.Passwords) == 0 && xFile.Password == "" {
		return extract7z(xFile)
	}

	// Try all the passwords.
	passwords := xFile.Passwords

	if xFile.Password != "" { // If a single password is provided, try it first.
		passwords = append([]string{xFile.Password}, xFile.Passwords...)
	}

	for idx, password := range passwords {
		// Copy the input so the retry keeps the logger, progress callbacks,
		// SquashRoot and the rest of the caller-provided configuration.
		attempt := *xFile
		attempt.Password = password

		size, files, archives, err := extract7z(&attempt)
		xFile.prog = attempt.prog

		switch {
		case err == nil:
			return size, files, archives, nil
		case IsLimitError(err):
			return size, files, archives, err
		case idx == len(passwords)-1:
			return size, files, archives, fmt.Errorf("used password %d of %d: %w", idx+1, len(passwords), err)
		}
	}

	// unreachable code
	return 0, nil, nil, nil
}

// sevenZipMissing reports a .7z.001 set whose start header records more bytes
// than the volumes on disk. A file that is not a .001, or whose header is not
// a 7z start header, returns nil so the normal open can report it. The set
// length is 32 plus the end-header offset and size, and the volumes are
// .001, .002 and so on, which is the walk sevenzip uses.
func sevenZipMissing(path string) error {
	header, ok := sevenZipStart(path)
	if !ok {
		return nil
	}

	offset := binary.LittleEndian.Uint64(header[12:20])
	size := binary.LittleEndian.Uint64(header[20:28])

	if offset > math.MaxUint64-sevenZipStartLen || size > math.MaxUint64-(sevenZipStartLen+offset) {
		return nil
	}

	return sevenZipShort(path, sevenZipStartLen+offset+size)
}

// sevenZipStart returns the start header of a .7z.001 set. Those 32 bytes can
// begin in .001 and continue in the next volume, which is how sevenzip reads
// them. ok is false when the file is not a .001, or the header cannot be
// checked here.
func sevenZipStart(path string) (header []byte, ok bool) {
	if !strings.HasSuffix(strings.ToLower(path), ".001") {
		return nil, false
	}

	header, ok = sevenZipPrefix(path)
	if !ok || !bytes.Equal(header[:len(sevenZipSig)], []byte(sevenZipSig)) {
		return nil, false
	}

	sum := crc32.ChecksumIEEE(header[12:sevenZipStartLen])
	if sum != binary.LittleEndian.Uint32(header[8:12]) {
		return nil, false
	}

	return header, true
}

// sevenZipPrefix reads the first 32 bytes of a .7z.001 set, continuing into
// .002 and on when a volume ends first. A missing volume or a short read
// returns false so the normal open can report it.
func sevenZipPrefix(path string) ([]byte, bool) {
	base := strings.TrimSuffix(path, filepath.Ext(path))
	buf := make([]byte, 0, sevenZipStartLen)

	for idx := 1; len(buf) < sevenZipStartLen; idx++ {
		part, ok := readVolumePart(fmt.Sprintf("%s.%03d", base, idx), sevenZipStartLen-len(buf))
		if !ok {
			return nil, false
		}

		buf = append(buf, part...)
	}

	return buf, true
}

// readVolumePart reads up to want bytes from one volume. A volume that ends
// early returns the bytes it had. A missing or empty volume returns false.
func readVolumePart(name string, want int) ([]byte, bool) {
	file, err := os.Open(name)
	if err != nil {
		return nil, false
	}

	buf := make([]byte, want)
	read, err := io.ReadFull(file, buf)
	_ = file.Close()

	if err == nil {
		return buf, true
	}

	if read > 0 && errors.Is(err, io.ErrUnexpectedEOF) {
		return buf[:read], true
	}

	return nil, false
}

// sevenZipShort reports the first missing volume when the volumes of a .7z.001
// set add up to less than want. Volumes are .001, .002 and so on.
func sevenZipShort(path string, want uint64) error {
	base := strings.TrimSuffix(path, filepath.Ext(path))

	var have uint64

	for idx := 1; ; idx++ {
		name := fmt.Sprintf("%s.%03d", base, idx)

		info, err := os.Stat(name)
		if err != nil {
			return sevenZipGap(err, name, have, want)
		}

		next, fits := addVolumeSize(have, info.Size())
		if !fits {
			return nil
		}

		have = next
	}
}

func sevenZipGap(err error, name string, have, want uint64) error {
	if errors.Is(err, os.ErrNotExist) && have < want {
		return fmt.Errorf("%w: %s", ErrMissingVolume, name)
	}

	return nil
}

func addVolumeSize(have uint64, size int64) (uint64, bool) {
	if size <= 0 {
		return have, true
	}

	part := uint64(size)
	if have > math.MaxUint64-part {
		return 0, false
	}

	return have + part, true
}

func extract7z(xFile *XFile) (uint64, []string, []string, error) {
	sevenZip, err := sevenzip.OpenReaderWithPassword(xFile.FilePath, xFile.Password)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s: os.Open: %w", xFile.FilePath, err)
	}

	tracker, headerErr := xFile.archiveProgress(getUncompressed7zSize(sevenZip, xFile))
	defer tracker.done() // getUncompressed7zSize closed sevenZip

	if headerErr != nil {
		return 0, nil, nil, headerErr
	}

	sevenZip, err = sevenzip.OpenReaderWithPassword(xFile.FilePath, xFile.Password)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s: os.Open: %w", xFile.FilePath, err)
	}
	defer sevenZip.Close()

	if xFile.FileWorkers > 1 {
		return xFile.extract7zParallel(sevenZip)
	}

	files := []string{}

	for _, zipFile := range sevenZip.File {
		if xFile.skipMember(zipFile.Name, zipFile.FileInfo().IsDir()) {
			continue
		}

		fSize, wfile, err := xFile.un7zip(zipFile)
		if err != nil {
			return xFile.prog.Wrote,
				files,
				normalizeVolumes(sevenZip.Volumes(), xFile.FilePath),
				fmt.Errorf("%s: %w", xFile.FilePath, err)
		}

		files = append(files, filepath.Join(xFile.OutputDir, zipFile.Name))
		xFile.Debugf("Wrote archived file: %s (%d bytes), total: %d files and %d bytes",
			wfile, fSize, xFile.prog.Files, xFile.prog.Wrote)
	}

	files, err = xFile.cleanup(files)

	return xFile.prog.Wrote, files, normalizeVolumes(sevenZip.Volumes(), xFile.FilePath), err
}

func getUncompressed7zSize(reader *sevenzip.ReadCloser, xFile *XFile) (total, compressed uint64, count int) {
	defer reader.Close()

	for _, zipFile := range reader.File {
		total += zipFile.UncompressedSize
		count++
	}

	volumes := normalizeVolumes(reader.Volumes(), xFile.FilePath)
	// Before the header ratio check. Sibling volumes are not FilePath.
	xFile.omitNoted(volumes...)
	compressed = archiveFileSizes(volumes...)

	return total, compressed, count
}

// sevenZipEntry holds a 7z file entry for the parallel dispatch pass.
type sevenZipEntry struct {
	sevenZipFile *sevenzip.File
}

// extract7zParallel extracts 7z files using a bounded worker pool.
// Pass 1 (sequential): create directories and build a list of file entries.
// Pass 2 (parallel): dispatch file writes to workers.
func (x *XFile) extract7zParallel(sevenZip *sevenzip.ReadCloser) (uint64, []string, []string, error) {
	entries, files, err := x.sevenZipPrepareEntries(sevenZip)
	if err != nil {
		return x.prog.Wrote, files, normalizeVolumes(sevenZip.Volumes(), x.FilePath), err
	}

	workerErr := dispatchWorkers(x.FileWorkers, entries, x.extract7zEntry)
	if workerErr != nil {
		return x.prog.Wrote, files, normalizeVolumes(sevenZip.Volumes(), x.FilePath), workerErr
	}

	files, err = x.cleanup(files)

	return x.prog.Wrote, files, normalizeVolumes(sevenZip.Volumes(), x.FilePath), err
}

// sevenZipPrepareEntries iterates all entries, creates directories, validates paths,
// and returns the list of file entries to extract in parallel.
func (x *XFile) sevenZipPrepareEntries(sevenZip *sevenzip.ReadCloser) ([]sevenZipEntry, []string, error) {
	entries := make([]sevenZipEntry, 0, len(sevenZip.File))
	files := make([]string, 0, len(sevenZip.File))

	for _, zipFile := range sevenZip.File {
		cleanPath := x.clean(zipFile.Name)

		if !x.pathWithinOutput(cleanPath) {
			return nil, files, fmt.Errorf("%s: %s: %w: %s (from: %s)",
				x.FilePath, zipFile.FileInfo().Name(), ErrInvalidPath, cleanPath, zipFile.Name)
		}

		if x.skipMember(cleanPath, zipFile.FileInfo().IsDir()) {
			continue
		}

		files = append(files, filepath.Join(x.OutputDir, zipFile.Name))

		if zipFile.FileInfo().IsDir() {
			err := x.mkDir(cleanPath, zipFile.Modified)
			if err != nil {
				return nil, files, fmt.Errorf("%s: making 7z dir: %w", x.FilePath, err)
			}

			continue
		}

		entries = append(entries, sevenZipEntry{sevenZipFile: zipFile})
	}

	return entries, files, nil
}

// extract7zEntry extracts a single 7z file entry (used by parallel workers).
func (x *XFile) extract7zEntry(entry sevenZipEntry) (err error) {
	zFile, err := entry.sevenZipFile.Open()
	if err != nil {
		return fmt.Errorf("%s: 7zFile.Open: %w", x.FilePath, err)
	}

	fileInfo := &file{
		Path:     x.clean(entry.sevenZipFile.Name),
		FileMode: entry.sevenZipFile.Mode(),
		Mtime:    entry.sevenZipFile.Modified,
		Atime:    entry.sevenZipFile.Accessed,
	}

	_, err = x.write7zFile(zFile, fileInfo, entry.sevenZipFile.CRC32, true)
	if err != nil {
		return fmt.Errorf("%s: %w: %s (from: %s)",
			entry.sevenZipFile.FileInfo().Name(), err, fileInfo.Path, entry.sevenZipFile.Name)
	}

	return nil
}

func (x *XFile) un7zip(zipFile *sevenzip.File) (size uint64, path string, err error) {
	zFile, err := zipFile.Open()
	if err != nil {
		return 0, zipFile.Name, fmt.Errorf("zipFile.Open: %w", err)
	}

	file := &file{
		Path:     x.clean(zipFile.Name),
		FileMode: zipFile.Mode(),
		Mtime:    zipFile.Modified,
		Atime:    zipFile.Accessed,
	}

	if !x.pathWithinOutput(file.Path) {
		_ = zFile.Close()
		// The file being written is trying to write outside of our base path. Malicious archive?
		return 0, file.Path, fmt.Errorf("%s: %w: %s (from: %s)",
			zipFile.FileInfo().Name(), ErrInvalidPath, file.Path, zipFile.Name)
	}

	if zipFile.FileInfo().IsDir() {
		x.Debugf("Writing archived directory: %s", file.Path)

		err = x.mkDir(file.Path, zipFile.Modified)
		closeNamed(zFile, &err)

		if err != nil {
			return 0, file.Path, fmt.Errorf("making zipFile dir: %w", err)
		}

		return 0, file.Path, nil
	}

	x.Debugf("Writing archived file: %s (packed: %d, unpacked: %d)",
		file.Path, zipFile.FileInfo().Size(), zipFile.UncompressedSize)

	size, err = x.write7zFile(zFile, file, zipFile.CRC32, false)
	if err != nil {
		return size, file.Path, fmt.Errorf("%s: %w: %s (from: %s)", zipFile.FileInfo().Name(), err, file.Path, zipFile.Name)
	}

	return size, file.Path, nil
}

// write7zFile copies a 7z member while hashing it, then checks the header CRC.
func (x *XFile) write7zFile(zFile io.ReadCloser, file *file, wantCRC uint32, parallel bool) (size uint64, err error) {
	reader, hasher := teeCRC32(zFile)
	file.Data = reader

	if parallel {
		size, err = x.writeParallel(file)
	} else {
		size, err = x.write(file)
	}

	closeNamed(zFile, &err)

	if err != nil {
		// writeFile removed any partial; see its doc for why not here.
		return size, err
	}

	err = checkCRC32(file.Path, hasher.Sum32(), wantCRC)

	return size, err
}
