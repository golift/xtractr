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
	extracted := map[string]rarMemberRef{}
	x.skippedLinks = nil

	for {
		header, err := rarReader.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}

			return files, fmt.Errorf("rarReader.Next: %w", err)
		}

		archivePath := x.clean(header.Name)

		path, wrote, err := x.unrarMember(rarReader, header, extracted)
		if err != nil {
			return files, err
		}

		if wrote {
			if len(x.skippedLinks) > 0 {
				delete(x.skippedLinks, archivePath) // A later entry can replace the skipped link.
				delete(x.skippedLinks, path)
			}

			files = append(files, path)
		}
	}

	return x.cleanup(files)
}

func (x *XFile) unrarMember(
	rarReader *rardecode.ReadCloser, header *rardecode.FileHeader, extracted map[string]rarMemberRef,
) (string, bool, error) {
	archivePath := x.clean(header.Name)
	file := &file{
		Path:     archivePath,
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
		file.FileMode |= os.ModeSymlink
	}

	if !x.pathWithinOutput(file.Path) {
		// The file being written is trying to write outside of our base path. Malicious archive?
		return "", false, fmt.Errorf("%s: %w: %s != %s (from: %s)",
			x.FilePath, ErrInvalidPath, file.Path, x.OutputDir, header.Name)
	}

	if header.IsDir {
		x.Debugf("Writing archived directory: %s", file.Path)

		err := x.mkDir(file.Path, header.ModificationTime)
		if err != nil {
			return "", false, fmt.Errorf("making rar file dir: %w", err)
		}

		return "", false, nil
	}

	if x.skipExtension(file.Path) {
		return "", false, nil
	}

	fSize, err := x.unrarFile(header, file, extracted, archivePath)
	if errors.Is(err, errSkipEntry) {
		return "", false, nil
	}

	if err != nil {
		return "", false, err
	}

	x.Debugf("Wrote archived file: %s (%d bytes), total: %d files and %d bytes",
		file.Path, fSize, x.prog.Files, x.prog.Wrote)

	return file.Path, true, nil
}

// unrarFile writes one RAR member. Hard links and identical-file copies have
// no payload; writing them as regular files leaves empty stubs.
func (x *XFile) unrarFile(
	header *rardecode.FileHeader, file *file, extracted map[string]rarMemberRef, archivePath string,
) (uint64, error) {
	switch header.LinkType {
	case rardecode.LinkTypeHardLink:
		return 0, x.unrarHardLink(file, extracted, archivePath)
	case rardecode.LinkTypeFileCopy:
		return x.unrarFileCopy(file, extracted, archivePath)
	case rardecode.LinkTypeUnixSymlink, rardecode.LinkTypeWindowsSymlink, rardecode.LinkTypeWindowsJunction:
		return 0, x.writeRARSymlink(file, extracted, archivePath)
	}

	if file.FileMode&os.ModeSymlink != 0 {
		return 0, x.writeRARSymlink(file, extracted, archivePath)
	}

	x.Debugf("Writing archived file: %s (packed: %d, unpacked: %d)",
		file.Path, header.PackedSize, header.UnPackedSize)

	return x.writeRARRegular(file, extracted, archivePath)
}

func (x *XFile) writeRARRegular(file *file, extracted map[string]rarMemberRef, archivePath string) (uint64, error) {
	size, out, err := x.writeMember(file, false)
	if err != nil {
		return size, err
	}

	if out.info == nil || !out.info.Mode().IsRegular() {
		return size, fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, file.Path)
	}

	x.rememberRAROutput(extracted, archivePath, out)

	return size, nil
}

func (x *XFile) writeRARSymlink(file *file, extracted map[string]rarMemberRef, archivePath string) error {
	linkName, err := x.rarSymlinkTarget(file)
	if err != nil {
		return err
	}

	if linkName == "" {
		x.Printf("Warning: skipping symlink with empty target: %s", file.Path)

		return errSkipEntry
	}

	err = x.mkDir(filepath.Dir(file.Path), file.Mtime)
	if err != nil {
		return fmt.Errorf("making rar symlink parent dir: %w", err)
	}

	linkWrite.Lock()
	defer linkWrite.Unlock()

	err = x.createSymlinkLocked(file.Path, linkName)
	if err != nil {
		return err
	}

	x.rememberRARLinkLocked(extracted, archivePath, file.Path)

	return nil
}

// rarSymlinkTarget returns the symlink text. RAR5 stores it in the redirection
// record; older archives store it as the member payload.
func (x *XFile) rarSymlinkTarget(file *file) (string, error) {
	if file.Linkname != "" {
		return file.Linkname, nil
	}

	if file.Data == nil {
		return "", nil
	}

	raw, err := io.ReadAll(io.LimitReader(file.Data, maxSymlinkTarget+1))
	if err != nil {
		return "", fmt.Errorf("reading archived symlink '%s' target: %w", file.Path, err)
	}

	if len(raw) > maxSymlinkTarget {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrSymlinkTooLong, file.Path)
	}

	return strings.TrimRight(string(raw), "\x00"), nil
}

func (x *XFile) unrarHardLink(file *file, extracted map[string]rarMemberRef, archivePath string) error {
	archiveDest := file.Path

	dest, err := x.rarDestPath(file.Path)
	if err != nil {
		return err
	}

	file.Path = dest

	err = x.mkDir(filepath.Dir(file.Path), file.Mtime)
	if err != nil {
		return fmt.Errorf("making rar hard link parent dir: %w", err)
	}

	archiveTarget, err := x.rarLinkTarget(file.Linkname)
	if err != nil {
		return err
	}

	if x.skipHardLink(archiveDest, archiveTarget) {
		return errSkipEntry
	}

	ref, err := x.requireRARExtracted(extracted, archiveTarget, file.Linkname)
	if err != nil {
		return err
	}

	return x.linkExtractedHardLink(file, ref, extracted, archivePath)
}

func (x *XFile) linkExtractedHardLink(
	file *file, ref rarMemberRef, extracted map[string]rarMemberRef, archivePath string,
) error {
	linkWrite.Lock()
	defer linkWrite.Unlock()

	err := x.checkRARMemberIdentity(ref, file.Linkname)
	if err != nil {
		return err
	}

	same, err := rarSameExtractedFile(file.Path, ref.path)
	if err != nil {
		return err
	}

	if same {
		x.Debugf("Skipping rar hard link onto its own target: %s", file.Path)
		x.rememberRARLinkLocked(extracted, archivePath, file.Path)

		return nil
	}

	targetInfo, err := os.Lstat(ref.path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w: %s => %s", x.FilePath, ErrLinkTarget, file.Path, file.Linkname)
		}

		return fmt.Errorf("%s: looking up rar hard link target: %w", x.FilePath, err)
	}

	rel, err := x.rarHardLinkRel(ref.path)
	if err != nil {
		return err
	}

	err = x.createHardLinkLocked(file.Path, rel)
	if err != nil {
		return err
	}

	err = x.keepRARHardLinkOnSymlinkLocked(file.Path, ref.path, pinFileInfo(targetInfo))
	if err != nil {
		return err
	}

	x.rememberRARLinkLocked(extracted, archivePath, file.Path)

	return nil
}

// rarHardLinkRel returns target relative to OutputDir. Parent directories are
// resolved so /var and /private/var compare equal, but the final component is
// left in place so a recorded symlink is linked as itself.
func (x *XFile) rarHardLinkRel(target string) (string, error) {
	resolved := filepath.Join(resolveExisting(filepath.Dir(target)), filepath.Base(target))
	if !pathWithin(resolveExisting(x.OutputDir), resolved) {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, target)
	}

	rel, err := filepath.Rel(resolveExisting(x.OutputDir), resolved)
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, target)
	}

	return rel, nil
}

// keepRARHardLinkOnSymlinkLocked repairs a hard link whose target was a symlink.
// Darwin's os.Link follows that symlink and would otherwise bind the referent,
// including a file this archive never extracted. The caller holds linkWrite.
func (x *XFile) keepRARHardLinkOnSymlinkLocked(dest, target string, targetInfo os.FileInfo) error {
	if targetInfo.Mode()&os.ModeSymlink == 0 {
		return nil
	}

	destInfo, err := os.Lstat(dest)
	if err != nil {
		return fmt.Errorf("%s: looking up rar hard link: %w", x.FilePath, err)
	}

	destInfo = pinFileInfo(destInfo)

	if destInfo.Mode()&os.ModeSymlink != 0 {
		return nil
	}

	current, err := os.Lstat(dest)
	if err != nil || !os.SameFile(pinFileInfo(current), destInfo) {
		return fmt.Errorf("%s: %w: %s no longer names the file written", x.FilePath, ErrInvalidPath, dest)
	}

	err = os.Remove(dest)
	if err != nil {
		return fmt.Errorf("%s: replacing followed rar hard link: %w", x.FilePath, err)
	}

	x.uncountExtracted()

	rel, err := filepath.Rel(filepath.Dir(dest), target)
	if err != nil {
		return fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, target)
	}

	return x.createSymlinkLocked(dest, rel)
}

// pinFileInfo loads a Lstat result's identity. On Windows, Lstat defers that
// lookup until SameFile, which would otherwise read whatever the path names later.
func pinFileInfo(info os.FileInfo) os.FileInfo {
	if info != nil {
		_ = os.SameFile(info, info)
	}

	return info
}

func rarSameExtractedFile(dest, target string) (bool, error) {
	if dest == target {
		return true, nil
	}

	destInfo, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		return false, fmt.Errorf("looking up rar hard link destination: %w", err)
	}

	targetInfo, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		return false, fmt.Errorf("looking up rar hard link target: %w", err)
	}

	return os.SameFile(pinFileInfo(destInfo), pinFileInfo(targetInfo)), nil
}

func (x *XFile) unrarFileCopy(file *file, extracted map[string]rarMemberRef, archivePath string) (uint64, error) {
	archiveDest := file.Path

	dest, err := x.rarDestPath(file.Path)
	if err != nil {
		return 0, err
	}

	file.Path = dest

	archiveTarget, err := x.rarLinkTarget(file.Linkname)
	if err != nil {
		return 0, err
	}

	if x.skipHardLink(archiveDest, archiveTarget) {
		return 0, errSkipEntry
	}

	ref, err := x.requireRARExtracted(extracted, archiveTarget, file.Linkname)
	if err != nil {
		return 0, err
	}

	src, err := x.openExtractedRegular(ref, extracted)
	if err != nil {
		return 0, err
	}

	x.Debugf("Writing archived file copy: %s => %s", file.Path, ref.path)

	tmp, dest, size, err := x.writeFileCopyTemp(file, src)
	closeErr := src.Close()

	if err != nil {
		// write already removed a partial temp file. A second os.Remove would
		// follow a parent that a concurrent link write redirected.
		return size, err
	}

	if closeErr != nil {
		tmp.remove()

		return size, fmt.Errorf("%s: closing rar file copy source: %w", x.FilePath, closeErr)
	}

	err = x.placeRARFileCopy(tmp, dest, extracted, archivePath)
	if err != nil {
		tmp.remove()

		file.Path = dest

		return size, err
	}

	x.renameWritten(tmp.path, dest)
	x.noteArchiveOutput(dest, size)
	file.Path = dest

	return size, nil
}

// rarMemberRef is the file this archive pass wrote for one member. path is the
// resolved location at write time, so a later parent-symlink change cannot
// redirect a hard link or copy onto a different file.
type rarMemberRef struct {
	path string
	info os.FileInfo
}

// rememberRAROutput records a regular file from the identity captured at the
// checked open. A later pathname lookup could observe a replacement.
func (x *XFile) rememberRAROutput(extracted map[string]rarMemberRef, archivePath string, out outputFile) {
	linkWrite.RLock()
	defer linkWrite.RUnlock()

	extracted[archivePath] = x.rarMemberFromOutput(out)
}

// rememberRARLinkLocked records a link while the caller holds exclusive linkWrite.
func (x *XFile) rememberRARLinkLocked(extracted map[string]rarMemberRef, archivePath, written string) {
	info, err := os.Lstat(written)
	if err != nil {
		extracted[archivePath] = rarMemberRef{path: written}

		return
	}

	extracted[archivePath] = x.rarMemberFromOutput(outputFile{path: written, info: pinFileInfo(info)})
}

func (x *XFile) rarMemberFromOutput(out outputFile) rarMemberRef {
	path := out.path
	info := out.info

	if info != nil && info.Mode()&os.ModeSymlink == 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil && x.resolvedWithinOutput(resolved) {
			path = filepath.Clean(resolved)
		}
	}

	return rarMemberRef{path: path, info: info}
}

// requireRARExtracted returns the member written for target in this archive pass.
// A pre-existing file in OutputDir is not a substitute, and the recorded file
// identity must still match.
func (x *XFile) requireRARExtracted(
	extracted map[string]rarMemberRef, target, linkName string,
) (rarMemberRef, error) {
	ref, ok := extracted[target]
	if !ok {
		return rarMemberRef{}, fmt.Errorf("%s: %w: %s", x.FilePath, ErrLinkTarget, linkName)
	}

	err := x.checkRARMemberIdentity(ref, linkName)
	if err != nil {
		return rarMemberRef{}, err
	}

	return ref, nil
}

// checkRARMemberIdentity reports whether ref.path still names the file recorded
// for this archive pass. Callers that create a link or open a copy source repeat
// this check while holding linkWrite.
func (x *XFile) checkRARMemberIdentity(ref rarMemberRef, linkName string) error {
	if ref.info == nil {
		return nil
	}

	info, err := os.Lstat(ref.path)
	if err != nil || !os.SameFile(pinFileInfo(info), ref.info) {
		return fmt.Errorf("%s: %w: %s", x.FilePath, ErrLinkTarget, linkName)
	}

	return nil
}

// rarDestPath checks that path stays inside OutputDir and applies the same
// NAME_MAX fallback used when writing a regular member.
func (x *XFile) rarDestPath(path string) (string, error) {
	if !x.pathWithinOutput(path) || !x.resolvedWithinOutput(filepath.Dir(path)) || !x.resolvedWithinOutput(path) {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, path)
	}

	_, err := os.Lstat(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}

	if !IsErrNameTooLong(err) {
		return "", fmt.Errorf("%s: looking up rar destination: %w", x.FilePath, err)
	}

	short, err := TruncatePathForFS(path)
	if err != nil {
		return "", err
	}

	if !x.pathWithinOutput(short) || !x.resolvedWithinOutput(short) {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, short)
	}

	return short, nil
}

// writeFileCopyTemp writes an identical-file copy to a fresh temporary inode.
// The caller closes the source and then places the temp file on the destination.
func (x *XFile) writeFileCopyTemp(file *file, src *os.File) (outputFile, string, uint64, error) {
	parent := filepath.Dir(file.Path)

	err := x.mkDir(parent, file.Mtime)
	if err != nil {
		return outputFile{}, file.Path, 0, fmt.Errorf("making rar file copy parent dir: %w", err)
	}

	tmpPath, err := x.reserveRARCopyTemp(parent)
	if err != nil {
		return outputFile{}, file.Path, 0, err
	}

	dest := file.Path
	file.Path = tmpPath
	file.Data = src

	size, out, err := x.writeMember(file, false)
	file.Path = dest

	if err != nil {
		return outputFile{}, dest, size, err
	}

	if out.info == nil || !out.info.Mode().IsRegular() {
		return outputFile{}, dest, size, fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, out.path)
	}

	return out, dest, size, nil
}

func (x *XFile) reserveRARCopyTemp(parent string) (string, error) {
	linkWrite.RLock()
	defer linkWrite.RUnlock()

	if !x.resolvedWithinOutput(parent) {
		return "", fmt.Errorf("%s: %w: %s resolves outside the output folder", x.FilePath, ErrInvalidPath, parent)
	}

	tmp, err := os.CreateTemp(parent, ".xtractr_rar_copy_")
	if err != nil {
		return "", fmt.Errorf("%s: creating rar file copy: %w", x.FilePath, err)
	}

	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)

	if !x.resolvedWithinOutput(tmpPath) {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, tmpPath)
	}

	return tmpPath, nil
}

// placeRARFileCopy renames the finished temp copy onto dest while no other
// archive link write can redirect the parent. The source handle is already
// closed so Windows can replace an existing destination.
func (x *XFile) placeRARFileCopy(
	tmp outputFile, dest string, extracted map[string]rarMemberRef, archivePath string,
) error {
	linkWrite.Lock()
	defer linkWrite.Unlock()

	if !x.pathWithinOutput(dest) || !x.resolvedWithinOutput(filepath.Dir(dest)) || !x.resolvedWithinOutput(dest) {
		return fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, dest)
	}

	if !x.resolvedWithinOutput(tmp.path) {
		return fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, tmp.path)
	}

	tmpInfo, err := os.Lstat(tmp.path)
	if err != nil {
		return fmt.Errorf("%s: looking up rar file copy: %w", x.FilePath, err)
	}

	if !tmpInfo.Mode().IsRegular() || tmp.info == nil || !os.SameFile(pinFileInfo(tmpInfo), tmp.info) {
		return fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, tmp.path)
	}

	err = x.renameRARFileCopy(tmp.path, dest)
	if err != nil {
		return err
	}

	x.rememberRAROutputLocked(extracted, archivePath, outputFile{path: dest, info: tmp.info})

	return nil
}

// rememberRAROutputLocked records a placed copy while the caller holds exclusive linkWrite.
func (x *XFile) rememberRAROutputLocked(extracted map[string]rarMemberRef, archivePath string, out outputFile) {
	extracted[archivePath] = x.rarMemberFromOutput(out)
}

func (x *XFile) renameRARFileCopy(tmpPath, dest string) error {
	err := renameOver(tmpPath, dest)
	if err == nil {
		return nil
	}

	destInfo, destErr := os.Lstat(dest)
	if destErr != nil || destInfo.IsDir() {
		return fmt.Errorf("%s: placing rar file copy: %w", x.FilePath, err)
	}

	rmErr := os.Remove(dest)
	if rmErr != nil {
		return fmt.Errorf("%s: placing rar file copy: %w", x.FilePath, err)
	}

	err = renameOver(tmpPath, dest)
	if err != nil {
		return fmt.Errorf("%s: placing rar file copy: %w", x.FilePath, err)
	}

	return nil
}

func (x *XFile) renameWritten(oldPath, newPath string) {
	plantedMu.Lock()
	defer plantedMu.Unlock()

	for idx := len(x.written) - 1; idx >= 0; idx-- {
		if x.written[idx] == oldPath {
			x.written[idx] = newPath

			return
		}
	}
}

// rarLinkTarget resolves a RAR5 redirection target with the same path checks
// used for tar hard links.
func (x *XFile) rarLinkTarget(linkName string) (string, error) {
	if linkName == "" {
		return "", fmt.Errorf("%s: %w: empty rar link target", x.FilePath, ErrLinkTarget)
	}

	if filepath.IsAbs(linkName) {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, linkName)
	}

	target := x.clean(linkName)
	if !x.pathWithinOutput(target) || !x.resolvedWithinOutput(target) {
		return "", fmt.Errorf("%s: %w: %s (from: %s)", x.FilePath, ErrInvalidPath, target, linkName)
	}

	return target, nil
}

// openExtractedRegular opens a previously extracted regular file without
// following a replacement symlink. Validation and open run under linkWrite so
// another extract cannot swap the recorded target first.
func (x *XFile) openExtractedRegular(ref rarMemberRef, extracted map[string]rarMemberRef) (*os.File, error) {
	linkWrite.RLock()
	defer linkWrite.RUnlock()

	err := x.checkRARMemberIdentity(ref, ref.path)
	if err != nil {
		return nil, err
	}

	target := ref.path

	before, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w: %s", x.FilePath, ErrLinkTarget, target)
		}

		return nil, fmt.Errorf("%s: looking up rar file copy target: %w", x.FilePath, err)
	}

	before = pinFileInfo(before)

	target, before, err = x.regularCopyTarget(target, before, extracted)
	if err != nil {
		return nil, err
	}

	return x.openRecordedRegular(ref, target, before)
}

func (x *XFile) openRecordedRegular(ref rarMemberRef, target string, before os.FileInfo) (*os.File, error) {
	src, err := os.Open(target)
	if err != nil {
		return nil, fmt.Errorf("%s: opening rar file copy target: %w", x.FilePath, err)
	}

	after, err := src.Stat()
	if err != nil {
		_ = src.Close()

		return nil, fmt.Errorf("%s: stat rar file copy target: %w", x.FilePath, err)
	}

	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		_ = src.Close()

		return nil, fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, target)
	}

	if ref.info != nil && ref.info.Mode().IsRegular() && !os.SameFile(ref.info, after) {
		_ = src.Close()

		return nil, fmt.Errorf("%s: %w: %s", x.FilePath, ErrLinkTarget, ref.path)
	}

	return src, nil
}

func (x *XFile) regularCopyTarget(
	target string, before os.FileInfo, extracted map[string]rarMemberRef,
) (string, os.FileInfo, error) {
	if before.Mode()&os.ModeSymlink != 0 {
		resolved, err := x.resolveExtractedFallback(target, extracted)
		if err != nil {
			return "", nil, err
		}

		target = resolved

		before, err = os.Lstat(target)
		if err != nil {
			return "", nil, fmt.Errorf("%s: looking up rar file copy target: %w", x.FilePath, err)
		}

		before = pinFileInfo(before)
	}

	if !before.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s: %w: %s is not a regular file", x.FilePath, ErrLinkTarget, target)
	}

	return target, before, nil
}

// resolveExtractedFallback follows a hard-link fallback symlink only when it
// lands on a regular file this archive pass already wrote.
func (x *XFile) resolveExtractedFallback(target string, extracted map[string]rarMemberRef) (string, error) {
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrLinkTarget, target)
	}

	resolved = filepath.Clean(resolved)
	if !x.resolvedWithinOutput(resolved) {
		return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrInvalidPath, target)
	}

	resolvedInfo, err := os.Lstat(resolved)
	if err != nil {
		return "", fmt.Errorf("%s: looking up rar file copy target: %w", x.FilePath, err)
	}

	resolvedInfo = pinFileInfo(resolvedInfo)

	for _, ref := range extracted {
		if ref.info != nil {
			if os.SameFile(ref.info, resolvedInfo) {
				return resolved, nil
			}

			continue
		}

		info, statErr := os.Lstat(ref.path)
		if statErr == nil && os.SameFile(pinFileInfo(info), resolvedInfo) {
			return resolved, nil
		}
	}

	return "", fmt.Errorf("%s: %w: %s", x.FilePath, ErrLinkTarget, target)
}
