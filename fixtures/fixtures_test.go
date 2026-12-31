package fixtures_test

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	"golift.io/xtractr/fixtures"
)

func TestFSContainsFixtureFiles(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	var found int

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasSuffix(name, ".go") {
			continue
		}

		found++

		_, err := fs.ReadFile(fixtures.FS, name)
		if err != nil {
			t.Errorf("embedded fixture %s: %v", name, err)
		}
	}

	if found == 0 {
		t.Fatal("no fixture files found")
	}

	err = fs.WalkDir(fixtures.FS, ".", func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if strings.HasSuffix(path, ".go") {
			t.Errorf("embedded Go source %s", path)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
