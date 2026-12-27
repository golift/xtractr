package xtractr

import (
	"testing"

	"github.com/bodgit/sevenzip"
	"github.com/stretchr/testify/require"
)

func TestSkipExtension7zValidatesPath(t *testing.T) {
	t.Parallel()

	input := &XFile{OutputDir: t.TempDir(), SkipExtensions: []string{"exe"}}
	entry := &sevenzip.File{}
	entry.Name = "../../evil.exe"
	reader := &sevenzip.ReadCloser{}
	reader.File = []*sevenzip.File{entry}

	_, _, err := input.un7zip(entry)
	require.ErrorIs(t, err, ErrInvalidPath)
	_, _, err = input.sevenZipPrepareEntries(reader)
	require.ErrorIs(t, err, ErrInvalidPath)
	require.Empty(t, input.skipped)
}
