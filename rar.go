package xtractr

/* How to extract a RAR file. */

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwaples/rardecode/v2"
)

const (
	rar4HeaderBytes     = 14
	rar4BlockPrefix     = 7
	rar4MainSize        = 13
	rar4MainType        = 0x73
	rar4FlagVolume      = 0x0001
	rar4FlagComment     = 0x0002
	rar4FlagNewNaming   = 0x0010
	rar4FlagFirstVolume = 0x0100
	rar4FlagBlockData   = 0x8000

	// rar4Marker is the RAR 1.5/4 signature. RAR5 uses 0x01 in the last byte.
	rar4Marker = "Rar!\x1a\x07\x00"
)

// ExtractRAR attempts to extract a file as a rar file.
func ExtractRAR(xFile *XFile) (size uint64, filesList, archiveList []string, err error) {
	if len(xFile.Passwords) == 0 && xFile.Password == "" {
		return extractRAR(xFile)
	}

	return forRARPassword(xFile, tryRAR)
}

// forRARPassword tries Password first, then each of Passwords, and finally no
// password. An incorrect password is retried. Any other error stops. try copies
// the attempt tracker back onto xFile, including the no-password fallback, so a
// later signature fallback keeps the same budget.
func forRARPassword(
	xFile *XFile,
	try func(*XFile, string) (uint64, []string, []string, error),
) (uint64, []string, []string, error) {
	passwords := xFile.Passwords

	if xFile.Password != "" { // If a single password is provided, try it first.
		passwords = append([]string{xFile.Password}, xFile.Passwords...)
	}

	for idx, password := range passwords {
		size, files, archives, err := try(xFile, password)

		switch {
		case err == nil:
			return size, files, archives, nil
		case IsLimitError(err):
			return size, files, archives, err
		case strings.Contains(err.Error(), "incorrect password"):
			// https://github.com/nwaples/rardecode/issues/28
			continue
		default:
			return size, files, archives, fmt.Errorf("used password %d of %d: %w", idx+1, len(passwords), err)
		}
	}

	return try(xFile, "")
}

// tryRAR runs one extractRAR attempt on a copy (so Password can change) and
// writes the attempt's progress tracker back onto xFile.
func tryRAR(xFile *XFile, password string) (uint64, []string, []string, error) {
	attempt := *xFile
	attempt.Password = password
	attempt.skipped = nil

	size, files, archives, err := extractRAR(&attempt)
	xFile.prog = attempt.prog
	xFile.skipped = attempt.skipped

	return size, files, archives, err
}

// extractRAR extracts a rar file. to a destination. This wraps github.com/nwaples/rardecode.
func extractRAR(xFile *XFile) (uint64, []string, []string, error) {
	total, compressed, count, err := rarSetHeaders(xFile)
	if err != nil {
		return 0, nil, nil, err
	}

	tracker, headerErr := xFile.archiveProgress(total, compressed, count)
	defer tracker.done()

	if headerErr != nil {
		return 0, nil, nil, headerErr
	}

	rarReader, err := rardecode.OpenReader(xFile.FilePath, rardecode.Password(xFile.Password)) // open it again.
	if err != nil {
		return 0, nil, nil, fmt.Errorf("rardecode.OpenReader: %w", err)
	}
	defer rarReader.Close()

	files, err := xFile.unrar(rarReader)
	if err != nil {
		volumes := normalizeVolumes(rarReader.Volumes(), xFile.FilePath)
		lastFile := volumes[len(volumes)-1]

		return xFile.prog.Wrote, files, volumes, fmt.Errorf("%s: %w", lastFile, err)
	}

	return xFile.prog.Wrote, files, normalizeVolumes(rarReader.Volumes(), xFile.FilePath), nil
}

// rarSetHeaders reads the headers of the RAR set that starts at xFile.FilePath
// and extracts nothing. It returns ErrMissingVolume when the set is not all
// on disk. total, compressed and count are what the ratio check needs, and
// they are zero when err is not nil. Only FilePath and Password are read.
func rarSetHeaders(xFile *XFile) (total, compressed uint64, count int, err error) {
	if rar4LaterVolume(xFile.FilePath) {
		return 0, 0, 0, fmt.Errorf("%w: %s", ErrMissingVolume, xFile.FilePath)
	}

	rarReader, err := rardecode.OpenReader(xFile.FilePath, rardecode.Password(xFile.Password))
	if err != nil {
		if errors.Is(err, rardecode.ErrBadVolumeNumber) {
			// A RAR5 main header carries its volume number, and the first open expects 0.
			return 0, 0, 0, fmt.Errorf("%w: %w", ErrMissingVolume, err)
		}

		return 0, 0, 0, fmt.Errorf("rardecode.OpenReader: %w", err)
	}

	return getUncompressedRarSize(rarReader, xFile) // closes rarReader
}

// rar4LaterVolume reports whether path is a RAR4 volume that follows another
// volume. rardecode does not read the first-volume flag, so a later volume
// opened on its own can look like a whole archive. A read error, a bad main
// header CRC, or any other signature returns false, and that file is left to
// the normal open.
func rar4LaterVolume(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()

	buf := make([]byte, rar4HeaderBytes)
	_, err = io.ReadFull(file, buf)

	if err != nil || !bytes.Equal(buf[:len(rar4Marker)], []byte(rar4Marker)) || buf[9] != rar4MainType {
		return false
	}

	flags := binary.LittleEndian.Uint16(buf[10:12])
	if flags&rar4FlagVolume == 0 || flags&rar4FlagFirstVolume != 0 {
		return false
	}

	// RAR 2.x set the volume flag and never the first-volume flag, and it
	// named a first volume .rar. RAR 3.0 and later set the first-volume flag.
	if flags&rar4FlagNewNaming == 0 && strings.EqualFold(filepath.Ext(path), ".rar") {
		return false
	}

	return rar4MainCRC(file, buf)
}

// rar4MainCRC reports whether buf's main header matches its CRC. The flags are
// trusted only after this, so a corrupt first volume is not a missing one.
// file is positioned just after the 14 bytes in buf.
func rar4MainCRC(file *os.File, buf []byte) bool {
	flags := binary.LittleEndian.Uint16(buf[10:12])
	if flags&rar4FlagBlockData != 0 {
		return false
	}

	size := int(binary.LittleEndian.Uint16(buf[12:14]))
	if flags&rar4FlagComment != 0 {
		if size < rar4MainSize {
			return false
		}

		size = rar4MainSize
	} else if size < rar4BlockPrefix {
		return false
	}

	extra := make([]byte, size-rar4BlockPrefix)

	_, err := io.ReadFull(file, extra)
	if err != nil {
		return false
	}

	sum := crc32.NewIEEE()
	_, _ = sum.Write(buf[9:rar4HeaderBytes])
	_, _ = sum.Write(extra)

	// The header stores the low 16 bits of the CRC32.
	stored := uint32(binary.LittleEndian.Uint16(buf[7:9]))

	return sum.Sum32()&0xffff == stored
}

// getUncompressedRarSize reads every file header, which walks every volume.
// Only io.EOF ends the archive. Any other error is returned: summing the
// volumes read so far would compare the claimed size against part of the
// archive and could report a false compression ratio cap hit.
func getUncompressedRarSize(
	rarReader *rardecode.ReadCloser, xFile *XFile,
) (total, compressed uint64, count int, err error) {
	defer rarReader.Close()

	for {
		header, nextErr := rarReader.Next()
		if nextErr != nil {
			volumes := normalizeVolumes(rarReader.Volumes(), xFile.FilePath)
			// Before the header ratio check. Sibling volumes are not FilePath.
			xFile.omitNoted(volumes...)
			compressed = archiveFileSizes(volumes...)

			return total, compressed, count, rarHeaderError(nextErr, count)
		}

		total += uint64(header.UnPackedSize)
		count++
	}
}

// rarHeaderError is nil at the end of the archive. A set that is not all on
// disk becomes ErrMissingVolume: the next volume is not there, a file runs
// past the last volume, or the first header continues a file from a volume
// that was not opened.
func rarHeaderError(err error, count int) error {
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case errors.Is(err, fs.ErrNotExist), // the next volume is not on disk
		errors.Is(err, rardecode.ErrUnexpectedArcEnd),               // a file runs past the last volume
		count == 0 && errors.Is(err, rardecode.ErrInvalidFileBlock): // the set starts in an earlier volume
		return fmt.Errorf("%w: %w", ErrMissingVolume, err)
	default:
		return fmt.Errorf("rarReader.Next: %w", err)
	}
}

func (x *XFile) unrar(rarReader *rardecode.ReadCloser) ([]string, error) {
	files := []string{}
	written := map[string]outputFile{}
	x.skippedLinks = nil

	for {
		header, err := rarReader.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}

			return files, fmt.Errorf("rarReader.Next: %w", err)
		}

		file := x.rarFile(rarReader, header)

		if !x.pathWithinOutput(file.Path) {
			// The file being written is trying to write outside of our base path. Malicious archive?
			return files, fmt.Errorf("%s: %w: %s != %s (from: %s)",
				x.FilePath, ErrInvalidPath, file.Path, x.OutputDir, header.Name)
		}

		if header.IsDir {
			x.Debugf("Writing archived directory: %s", file.Path)

			err = x.mkDirEntry(file.Path, header.Mode(), header.ModificationTime)
			if err != nil {
				return files, fmt.Errorf("making rar file dir: %w", err)
			}

			continue
		}

		if x.skipExtension(file.Path) {
			continue
		}

		x.Debugf("Writing archived file: %s (packed: %d, unpacked: %d)",
			file.Path, header.PackedSize, header.UnPackedSize)

		fSize, err := x.writeRAR(file, header.LinkType, written)
		if errors.Is(err, errSkipEntry) {
			continue
		}

		if err != nil {
			return files, err
		}

		files = append(files, file.Path)
		x.Debugf("Wrote archived file: %s (%d bytes), total: %d files and %d bytes",
			file.Path, fSize, x.prog.Files, x.prog.Wrote)
	}

	return x.cleanup(files)
}

func (x *XFile) rarFile(rarReader *rardecode.ReadCloser, header *rardecode.FileHeader) *file {
	out := &file{
		Path:     x.clean(header.Name),
		Data:     rarReader,
		FileMode: header.Mode(),
		Mtime:    header.ModificationTime,
		Atime:    header.AccessTime,
		Linkname: header.LinkTarget,
	}

	// RAR5 stores symlink targets in a redirection record (not file payload).
	// Mode() already flags unix/windows symlinks; junctions still need ModeSymlink.
	switch header.LinkType {
	case rardecode.LinkTypeUnixSymlink, rardecode.LinkTypeWindowsSymlink, rardecode.LinkTypeWindowsJunction:
		out.FileMode |= os.ModeSymlink
	}

	return out
}

// writeRAR writes one member. A RAR5 hard link or identical-file copy has no
// payload, only the name of an earlier member. written maps each member name
// to the regular file this pass wrote for it, and only those can be a source.
func (x *XFile) writeRAR(file *file, linkType byte, written map[string]outputFile) (uint64, error) {
	name := file.Path

	if linkType == rardecode.LinkTypeHardLink || linkType == rardecode.LinkTypeFileCopy {
		return x.writeRARLink(file, linkType == rardecode.LinkTypeHardLink, written)
	}

	delete(written, name)

	size, err := x.write(file)
	if err != nil {
		return size, err
	}

	delete(x.skippedLinks, name) // This entry replaces a skipped link.

	if file.FileMode&os.ModeSymlink == 0 {
		noteRAR(written, name, file.Path)
	}

	return size, nil
}

// writeRARLink links or copies an earlier member. It fails when that member was
// not extracted, so the caller does not treat an empty file as a good extract.
func (x *XFile) writeRARLink(file *file, hard bool, written map[string]outputFile) (uint64, error) {
	name := file.Path

	source, err := x.rarLinkSource(file, written)
	if err != nil {
		return 0, err
	}

	if !x.resolvedWithinOutput(filepath.Dir(file.Path)) {
		return 0, fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, file.Path)
	}

	var size uint64

	switch linked, err := x.hardLinkRAR(file, source, hard); {
	case err != nil:
		return 0, err
	case linked:
		written[name] = outputFile{path: file.Path, info: source.info}
	default:
		size, err = x.copyRAR(file, source)
		if err != nil {
			return size, err
		}

		noteRAR(written, name, file.Path)
	}

	delete(x.skippedLinks, name)

	return size, nil
}

// rarLinkSource returns the file this pass wrote for the member a link names.
func (x *XFile) rarLinkSource(file *file, written map[string]outputFile) (outputFile, error) {
	target := x.clean(file.Linkname)
	if filepath.IsAbs(file.Linkname) || !x.pathWithinOutput(target) {
		return outputFile{}, fmt.Errorf("%s: %w: %s (from: %s)", x.FilePath, ErrInvalidPath, target, file.Linkname)
	}

	if x.skipHardLink(file.Path, target) {
		return outputFile{}, errSkipEntry
	}

	source, found := written[target]
	if !found || !source.isAt(source.path) || !x.resolvedWithinOutput(source.path) {
		return outputFile{}, fmt.Errorf("%s: %w: %s => %s", x.FilePath, ErrLinkTarget, file.Path, file.Linkname)
	}

	return source, nil
}

// hardLinkRAR reports true when file.Path needs no copy: it is a hard link to
// source, or it is source. When the link cannot be made the caller writes a
// copy, because a symlink breaks once either file is moved.
func (x *XFile) hardLinkRAR(file *file, source outputFile, hard bool) (bool, error) {
	if source.isAt(file.Path) {
		// Two hard links are the same file too. A copy must replace one of
		// those, but not the source itself under another spelling of its path.
		// Names that differ only by case stay linked: on most Windows and macOS
		// disks they are one file, and replacing it would delete the source.
		return hard || strings.EqualFold(resolveExisting(file.Path), resolveExisting(source.path)), nil
	}

	if !hard {
		return false, nil
	}

	rel, err := filepath.Rel(x.OutputDir, source.path)
	if err != nil {
		return false, fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, source.path)
	}

	err = x.mkDir(filepath.Dir(file.Path), time.Time{})
	if err != nil {
		return false, fmt.Errorf("making rar link parent dir: %w", err)
	}

	err = x.createHardLink(file.Path, rel)
	if IsLimitError(err) || errors.Is(err, ErrInvalidPath) {
		return false, err
	}

	if err != nil {
		x.Debugf("Copying archived hard link: %s: %v", file.Path, err)

		return false, nil
	}

	if !source.isAt(file.Path) { // createHardLink wrote its symlink fallback.
		x.uncountExtracted()

		return false, nil
	}

	return true, nil
}

// copyRAR writes source's data to file.Path as a separate file.
func (x *XFile) copyRAR(file *file, source outputFile) (uint64, error) {
	err := x.clearRARCopy(file.Path)
	if err != nil {
		return 0, err
	}

	src, err := os.Open(source.path)
	if err != nil {
		return 0, fmt.Errorf("%s: opening rar file copy source: %w", x.FilePath, err)
	}
	defer src.Close()

	file.Data = src

	return x.write(file)
}

// clearRARCopy removes an old file at path. It can be a hard link to the
// source, and writing through it would truncate both.
func (x *XFile) clearRARCopy(path string) error {
	linkWrite.RLock()
	defer linkWrite.RUnlock()

	if !x.resolvedWithinOutput(filepath.Dir(path)) {
		return fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, path)
	}

	info, err := os.Lstat(path)
	if err != nil || info.IsDir() {
		return nil
	}

	err = os.Remove(path)
	if err != nil {
		return fmt.Errorf("%s: replacing file with rar file copy: %w", x.FilePath, err)
	}

	return nil
}

// noteRAR records the regular file written for name. The identity is read after
// the write, because exFAT changes it when an empty file gets its first data.
// On Windows, Lstat leaves the identity unread and the first SameFile call opens
// the path to get it. Calling it here reads this file, not a later replacement.
func noteRAR(written map[string]outputFile, name, path string) {
	info, err := os.Lstat(path)
	if err == nil && info.Mode().IsRegular() && os.SameFile(info, info) {
		written[name] = outputFile{path: path, info: info}
	}
}

// isAt reports whether path names this file.
func (f outputFile) isAt(path string) bool {
	info, err := os.Lstat(path)

	return err == nil && os.SameFile(info, f.info)
}
