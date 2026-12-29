package xtractr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Unpackerr/iso9660"
)

// ExtractISO writes an ISO's contents to disk.
// It tries UDF first (which preserves full filenames), then falls back
// to ISO9660 (with Joliet support) if UDF parsing fails.
func ExtractISO(xFile *XFile) (size uint64, filesList []string, err error) {
	openISO, err := os.Open(xFile.FilePath) // os.Open on purpose.
	if err != nil {
		return 0, nil, fmt.Errorf("os.Open: %w", err)
	}
	defer openISO.Close()

	// Try UDF first — it preserves full-length filenames.
	size, filesList, udfErr := extractUDF(xFile, openISO)
	if udfErr == nil {
		xFile.Debugf("Extracted %s via UDF path", xFile.FilePath)

		// Outside extractUDF: a squash error must not fall through to ISO 9660,
		// which would extract the same image a second time.
		filesList, err = xFile.cleanup(filesList)

		return size, filesList, err
	}

	if IsLimitError(udfErr) {
		if xFile.prog != nil {
			xFile.prog.done()
		}

		return size, filesList, udfErr
	}

	xFile.Debugf("UDF extraction failed for %s, falling back to ISO9660: %v", xFile.FilePath, udfErr)

	return extractISO9660(xFile, openISO, udfErr)
}

func extractISO9660(xFile *XFile, openISO *os.File, udfErr error) (uint64, []string, error) {
	image, isoErr := iso9660.OpenImage(openISO)
	if isoErr != nil {
		if xFile.prog != nil {
			xFile.prog.done()
		}

		// ISO9660 reports BEA01 as "UDF volumes are not supported". The UDF reader
		// already ran, so its error is the one that describes this file.
		if errors.Is(isoErr, iso9660.ErrUDFNotSupported) {
			return 0, nil, udfErr
		}

		return 0, nil, fmt.Errorf("failed to open iso image: %w", isoErr)
	}

	tracker, headerErr := xFile.archiveProgress(getUncompressedIsoSize(image))
	defer tracker.done()

	if headerErr != nil {
		return 0, nil, headerErr
	}

	iso, err := iso9660.OpenImage(xFile.prog.readAter(openISO))
	if err != nil {
		return 0, nil, fmt.Errorf("failed to open iso image: %w", err)
	}

	root, err := iso.RootDir()
	if err != nil {
		return 0, nil, fmt.Errorf("failed to open iso root: %w", err)
	}

	size, files, err := xFile.uniso(root, "")
	if err != nil {
		return size, files, err
	}

	// Once for the whole image. uniso used to squash at every directory, so
	// /dir/sub/file and /dir/file beside /readme.txt both flattened.
	files, err = xFile.cleanup(files)

	return size, files, err
}

//nolint:unparam // so we can pass it in.
func getUncompressedIsoSize(image *iso9660.Image) (total, _ uint64, count int) {
	if image == nil {
		return total, 0, count
	}

	var loop func(isoFile *iso9660.File)

	loop = func(isoFile *iso9660.File) {
		children, err := isoFile.GetChildren()
		if err != nil {
			return
		}

		for _, child := range children {
			count++

			if child.IsDir() {
				loop(child)
				continue
			}

			total += uint64(child.Size())
		}
	}

	root, err := image.RootDir()
	if err != nil {
		return total, 0, count
	}

	loop(root)

	return total, 0, count
}

func (x *XFile) uniso(isoFile *iso9660.File, parent string) (uint64, []string, error) {
	itemName := filepath.Join(parent, isoFile.Name())

	if isoFile.Name() == string([]byte{0}) { // root directory - extract to output dir directly.
		itemName = ""
	}

	if !isoFile.IsDir() { // it's a file
		return x.unisofile(isoFile, itemName)
	}

	if itemName != "" {
		dirPath := x.clean(itemName)
		if !x.pathWithinOutput(dirPath) {
			// The directory is trying to land outside of our base path. Malicious ISO?
			return 0, nil, fmt.Errorf("%s: %w: %s (from: %s)",
				x.FilePath, ErrInvalidPath, dirPath, isoFile.Name())
		}

		err := x.mkDirEntry(dirPath, isoFile.Mode(), isoFile.ModTime())
		if err != nil {
			return 0, nil, fmt.Errorf("making iso directory %s: %w", isoFile.Name(), err)
		}
	}

	children, err := isoFile.GetChildren()
	if err != nil {
		return 0, nil, fmt.Errorf("getting children for %s: %w", isoFile.Name(), err)
	}

	files := []string{}
	size := uint64(0)

	for _, child := range children {
		childSize, childFiles, err := x.uniso(child, itemName)
		if err != nil {
			return size + childSize, files, err
		}

		size += childSize

		files = append(files, childFiles...)
	}

	return size, files, nil
}

func (x *XFile) unisofile(isoFile *iso9660.File, wfile string) (uint64, []string, error) {
	file := &file{
		Path:     x.clean(wfile),
		Data:     isoFile.Reader(),
		FileMode: isoFile.Mode(),
		Mtime:    isoFile.ModTime(),
	}

	if !x.pathWithinOutput(file.Path) {
		// The file being written is trying to write outside of our base path. Malicious ISO?
		return 0, nil, fmt.Errorf("%s: %w: %s != %s (from: %s)",
			x.FilePath, ErrInvalidPath, file.Path, x.OutputDir, isoFile.Name())
	}

	if x.skipExtension(file.Path) {
		return 0, nil, nil
	}

	x.Debugf("Writing archived file: %s (bytes: %d)", file.Path, isoFile.Size())

	size, err := x.write(file)
	x.Debugf("Wrote archived file: %s (%d bytes), total: %d files and %d bytes",
		file.Path, size, x.prog.Files, int64(x.prog.Wrote))

	return size, []string{file.Path}, err
}
