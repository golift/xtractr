package xtractr

import (
	"compress/bzip2"
	"compress/gzip"
	"fmt"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/s2"
	"github.com/klauspost/compress/snappy"
	"github.com/klauspost/compress/zlib"
	"github.com/klauspost/compress/zstd"
	"github.com/pierrec/lz4/v4"
	lzw "github.com/sshaman1101/dcompress"
	"github.com/therootcompany/xz"
	"github.com/ulikunitz/xz/lzma"
)

// ExtractXZ extracts an XZ-compressed file. A single file.
func ExtractXZ(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := xz.NewReader(xFile.prog.reader(compressedFile), 0)
	if err != nil {
		return 0, nil, fmt.Errorf("xz.NewReader: %w", err)
	}

	// xz.Reader has no Close; CRC64 is checked when Read hits EOF.

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".xz"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractZlib extracts a zlib-compressed file. A single file.
func ExtractZlib(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := zlib.NewReader(xFile.prog.reader(compressedFile))
	if err != nil {
		return 0, nil, fmt.Errorf("zlib.NewReader: %w", err)
	}

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".zz", ".zlib"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
	}

	defer closeNamed(zipReader, &err)

	return xFile.writeDecompressed(file)
}

// ExtractLZMA extracts an lzma-compressed file. A single file.
func ExtractLZMA(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := lzma.NewReader(xFile.prog.reader(compressedFile))
	if err != nil {
		return 0, nil, fmt.Errorf("lzma.NewReader: %w", err)
	}

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".lzma", ".lz", ".lzip"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractLZMA2 extracts an lzma2-compressed file. A single file.
func ExtractLZMA2(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := lzma.NewReader2(xFile.prog.reader(compressedFile))
	if err != nil {
		return 0, nil, fmt.Errorf("lzma.NewReader2: %w", err)
	}

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".lzma", ".lzma2"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractZstandard extracts a Zstandard-compressed file. A single file.
func ExtractZstandard(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := zstd.NewReader(xFile.prog.reader(compressedFile))
	if err != nil {
		return 0, nil, fmt.Errorf("zstd.NewReader: %w", err)
	}
	// Close releases the decoder pool. Frame checksums surface on Read as zstd.ErrCRCMismatch.
	defer zipReader.Close()

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".zstd", ".zst"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractLZW extracts an LZW-compressed file. A single file.
func ExtractLZW(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := lzw.NewReader(xFile.prog.reader(compressedFile))
	if err != nil {
		return 0, nil, fmt.Errorf("lzw.NewReader: %w", err)
	}

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".Z"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractLZ4 extracts an LZ4-compressed file. A single file.
func ExtractLZ4(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	reader := lz4.NewReader(xFile.prog.reader(compressedFile))
	xFile.prog.Total = uint64(reader.Size())

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".lz4"),
		Data:     reader,
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractSnappy extracts a snappy-compressed file. A single file.
func ExtractSnappy(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".snappy", ".sz"),
		Data:     snappy.NewReader(xFile.prog.reader(compressedFile)),
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractS2 extracts a Snappy2-compressed file. A single file.
func ExtractS2(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".s2"),
		Data:     s2.NewReader(xFile.prog.reader(compressedFile)),
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractBrotli extracts a Brotli-compressed file. A single file.
func ExtractBrotli(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".brotli", ".br"),
		Data:     brotli.NewReader(xFile.prog.reader(compressedFile)),
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractBzip extracts a bzip2-compressed file. That is, a single file.
func ExtractBzip(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".bz", ".bz2"),
		Data:     bzip2.NewReader(xFile.prog.reader(compressedFile)),
		FileMode: xFile.FileMode,
	}

	return xFile.writeDecompressed(file)
}

// ExtractGzip extracts a gzip-compressed file. That is, a single file.
func ExtractGzip(xFile *XFile) (size uint64, filesList []string, err error) {
	compressedFile, stat, err := openStatFile(xFile.FilePath)
	if err != nil {
		return 0, nil, err
	}
	defer compressedFile.Close()

	defer xFile.newProgress(0, uint64(stat.Size()), 1).done()

	zipReader, err := gzip.NewReader(xFile.prog.reader(compressedFile))
	if err != nil {
		return 0, nil, fmt.Errorf("gzip.NewReader: %w", err)
	}

	// Get the absolute path of the file being written.
	file := &file{
		Path:     xFile.clean(xFile.FilePath, ".gz"),
		Data:     zipReader,
		FileMode: xFile.FileMode,
		Mtime:    zipReader.ModTime,
	}

	defer closeNamed(zipReader, &err)

	return xFile.writeDecompressed(file)
}

// writeDecompressed returns no output path for a skipped or failed single-file
// stream. writeFile owns cleanup of any partial output.
func (x *XFile) writeDecompressed(output *file) (uint64, []string, error) {
	if x.skipExtension(output.Path) {
		return 0, nil, nil
	}

	size, err := x.write(output)
	if err != nil {
		return size, nil, err
	}

	return size, []string{output.Path}, nil
}
