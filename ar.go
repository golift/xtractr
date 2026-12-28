package xtractr

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/peterebden/ar"
)

// ExtractAr extracts a raw ar archive. Used by debian (.deb) packages.
func ExtractAr(xFile *XFile) (size uint64, filesList []string, err error) {
	arFile, err := os.Open(xFile.FilePath)
	if err != nil {
		return 0, nil, fmt.Errorf("os.Open: %w", err)
	}

	tracker, headerErr := xFile.archiveProgress(getUncompressedArSize(arFile))
	defer tracker.done() // getUncompressedArSize closed arFile

	if headerErr != nil {
		return 0, nil, headerErr
	}

	arFile, err = os.Open(xFile.FilePath)
	if err != nil {
		return 0, nil, fmt.Errorf("os.Open: %w", err)
	}

	defer arFile.Close()

	files, err := xFile.unAr(xFile.prog.reader(arFile))

	return xFile.prog.Wrote, files, err
}

func (x *XFile) unAr(reader io.Reader) ([]string, error) {
	arReader := ar.NewReader(reader)
	files := []string{}

	for {
		header, err := arReader.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}

			return files, fmt.Errorf("%s: arReader.Next: %w", x.FilePath, err)
		}

		file := &file{
			Path:     x.clean(header.Name),
			Data:     arReader,
			FileMode: os.FileMode(header.Mode),
			Mtime:    header.ModTime,
		}

		if !x.pathWithinOutput(file.Path) {
			// The file being written is trying to write outside of our base path. Malicious archive?
			return files, fmt.Errorf("%s: %w: %s (from: %s)", x.FilePath, ErrInvalidPath, file.Path, header.Name)
		}

		// ar format does not store directory paths. Flat list of files.

		if x.skipExtension(file.Path) {
			continue
		}

		fSize, err := x.write(file)
		if err != nil {
			return files, err
		}

		files = append(files, file.Path)
		x.Debugf("Wrote archived file: %s (%d bytes), total: %d files and %d bytes",
			file.Path, fSize, x.prog.Files, x.prog.Wrote)
	}

	return x.cleanup(files)
}

// ar files are not compressed.
func getUncompressedArSize(arFile *os.File) (total, compressed uint64, count int) {
	defer arFile.Close()

	arReader := ar.NewReader(arFile)

	for {
		header, err := arReader.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return total, 0, count
			}

			return total, 0, count
		}

		total += uint64(header.Size)
		count++
	}
}
