package xtractr

import (
	"errors"
	"strings"
	"syscall"
)

// Package-level errors for extraction and queue operations.
var (
	ErrNameTooLong = errors.New("could not find available truncated path after 999 attempts")

	// Queue / start.

	ErrQueueStopped       = errors.New("extractor queue stopped, cannot extract")
	ErrNoCompressedFiles  = errors.New("no compressed files found")
	ErrUnknownArchiveType = errors.New("unknown archive file type")
	ErrChecksum           = errors.New("archived file checksum mismatch")
	ErrInvalidPath        = errors.New("archived file contains invalid path")
	ErrInvalidHead        = errors.New("archived file contains invalid header file")
	ErrSymlinkTooLong     = errors.New("archived symlink target exceeds maximum length")
	ErrQueueRunning       = errors.New("extractor queue running, cannot start")
	ErrNoConfig           = errors.New("call NewQueue() to initialize a queue")
	ErrNoLogger           = errors.New("xtractr.Config.Logger must be non-nil")

	// Extract open. Unix surfaces this as ELOOP (O_NOFOLLOW); Windows as a
	// reparse point opened with FILE_FLAG_OPEN_REPARSE_POINT.
	errExtractSymlink      = errors.New("refusing to write through a symbolic link")
	errExtractNotRegular   = errors.New("refusing to extract onto a non-regular file")
	errExtractConflict     = errors.New("too many concurrent changes at the extract path")
	errNotDirectory        = errors.New("path exists and is not a directory")
	errExtractListingEmpty = errors.New("extracted files not visible in output directory")

	// ErrBlockedExtension is returned before writing a file or link with a blocked extension.
	ErrBlockedExtension = errors.New("blocked output file extension")
	// ErrMaxBytes is returned when uncompressed bytes written exceed MaxBytes (0 is unlimited).
	ErrMaxBytes = errors.New("extracted size exceeds maximum bytes")
	// ErrMaxFiles is returned when files, directories, and symlinks created exceed MaxFiles (0 is unlimited).
	ErrMaxFiles = errors.New("extracted file count exceeds maximum")
	// ErrMaxRatio is returned when bytesWritten / archiveFileSize exceeds MaxRatio (0 is unlimited).
	ErrMaxRatio = errors.New("extracted size exceeds maximum compression ratio")
	// ErrMaxNested is returned when archives found in extract output exceed MaxNested.
	ErrMaxNested = errors.New("nested archive count exceeds maximum")
	// ErrMissingVolume is returned when a multi-volume RAR or 7-Zip set is not
	// all on disk. That includes a later volume that has not arrived yet and a
	// first volume that is missing, so a later volume was opened in its place.
	// It is not a limit error: a later attempt can succeed once every volume
	// is present.
	ErrMissingVolume = errors.New("archive volume missing")
	// ErrArchiveSymlink is returned when the archive path is a symbolic link.
	ErrArchiveSymlink = errors.New("refusing to extract a symbolic link as an archive")
	// ErrAsideTaken is returned when the name an entry is set aside under, while
	// an archived link replaces it or a squashed root's children move up, is
	// already in use: <name>.<brand>_aside exists, is a child of the squashed
	// root, or is looked up by a link already in the output folder.
	ErrAsideTaken = errors.New("name for setting an entry aside is in use")

	// CUE sheet.

	ErrNoCueFile        = errors.New("cue sheet does not reference a FILE")
	ErrNoTracks         = errors.New("cue sheet contains no tracks")
	ErrAudioNotFound    = errors.New("audio file referenced by cue sheet not found")
	ErrUnsupportedAudio = errors.New("cue sheet references unsupported audio format (only FLAC and APE are supported)")
	// ErrTrackTooShort is returned when a CUE track holds fewer samples than the
	// FLAC minimum block size; encoding it would record an invalid STREAMINFO.
	ErrTrackTooShort = errors.New("cue track is shorter than the minimum FLAC block size")
	// ErrUnsupportedAPEOutput is returned when APEOpts.Output is not ape, wav, or flac.
	ErrUnsupportedAPEOutput = errors.New("unsupported ape output format")
	// ErrAPEOverwrite is returned when decoded APE output would replace the source file.
	ErrAPEOverwrite = errors.New("refusing to overwrite the ape source")

	// RPM.

	ErrUnsupportedRPMCompression = errors.New("unsupported rpm compression")
	ErrUnsupportedRPMArchiveFmt  = errors.New("unsupported rpm archive format")
)

// IsLimitError reports whether err is a configured extract cap: MaxBytes,
// MaxFiles, MaxRatio, MaxNested, a blocked extension, or a symlink used as an archive.
func IsLimitError(err error) bool {
	return errors.Is(err, ErrMaxBytes) || errors.Is(err, ErrMaxFiles) ||
		errors.Is(err, ErrMaxRatio) || errors.Is(err, ErrMaxNested) ||
		errors.Is(err, ErrArchiveSymlink) || errors.Is(err, ErrBlockedExtension)
}

// ExtractError is a rich error type that can carry multiple errors and warnings
// from an extraction attempt. Consumers can use errors.As to retrieve it.
type ExtractError struct {
	// Errs holds all errors encountered during extraction attempts.
	Errs []error
	// Warnings holds non-fatal messages such as extension mismatches or truncated names.
	Warnings []string
	// FilePath is the path to the archive that failed to extract.
	FilePath string
	// OutputDir is the directory where extraction was attempted.
	OutputDir string
	// BytesWritten is the number of bytes written before the error (partial progress).
	BytesWritten uint64
	// ArchiveType is the detected or expected archive type (e.g. "zip", "tar.gz", "7z").
	ArchiveType string
}

// NewExtractError wraps a single error as an ExtractError with optional context.
// filePath and outputDir are the archive path and extraction output directory;
// archiveType is e.g. "zip", "tar.gz". Pass empty strings for unknown.
func NewExtractError(err error, filePath, outputDir string, bytesWritten uint64, archiveType string) *ExtractError {
	if err == nil {
		return nil
	}

	return &ExtractError{
		Errs:         []error{err},
		FilePath:     filePath,
		OutputDir:    outputDir,
		BytesWritten: bytesWritten,
		ArchiveType:  archiveType,
	}
}

// Error satisfies the error interface. It returns a combined message from all errors.
func (e *ExtractError) Error() string {
	msgs := strings.Builder{}
	for _, err := range e.Errs {
		if msgs.Len() > 0 {
			msgs.WriteString("; ")
		}

		msgs.WriteString(err.Error())
	}

	msg := "extraction failed: " + msgs.String()
	if e.FilePath != "" {
		msg += " (file: " + e.FilePath + ")"
	}

	return msg
}

// Unwrap returns the list of wrapped errors for use with errors.Is and errors.As.
func (e *ExtractError) Unwrap() []error {
	return e.Errs
}

// HasWarnings returns true if any non-fatal warnings were collected.
func (e *ExtractError) HasWarnings() bool {
	return len(e.Warnings) > 0
}

// WrapExtractError ensures the error is an ExtractError with context from xFile.
// If err is already an *ExtractError, its context fields are filled from xFile when empty.
// If err is nil, returns nil. xFile may be nil when only path/context are available.
func WrapExtractError(err error, xFile *XFile, bytesWritten uint64, archiveType string) error {
	if err == nil {
		return nil
	}

	var extErr *ExtractError
	if !errors.As(err, &extErr) {
		filePath := ""
		outputDir := ""

		if xFile != nil {
			filePath = xFile.FilePath
			outputDir = xFile.OutputDir
		}

		return NewExtractError(err, filePath, outputDir, bytesWritten, archiveType)
	}

	if xFile != nil {
		if extErr.FilePath == "" {
			extErr.FilePath = xFile.FilePath
		}

		if extErr.OutputDir == "" {
			extErr.OutputDir = xFile.OutputDir
		}
	}

	if extErr.BytesWritten == 0 {
		extErr.BytesWritten = bytesWritten
	}

	if extErr.ArchiveType == "" {
		extErr.ArchiveType = archiveType
	}

	return extErr
}

// IsErrNameTooLong reports whether err indicates a "file name too long" condition.
// On Unix this corresponds to syscall.ENAMETOOLONG; it also matches the
// "file name too long" error message so it works on all platforms (e.g. Windows).
func IsErrNameTooLong(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, syscall.ENAMETOOLONG) {
		return true
	}

	return strings.Contains(err.Error(), "file name too long")
}
