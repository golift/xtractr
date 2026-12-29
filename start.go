package xtractr

import (
	"os"
)

// Sane defaults.
const (
	DefaultDirMode  = 0o755
	DefaultFileMode = 0o644
	DefaultSuffix   = "_xtractr"
	// DefaultBufferSize is the size of the extraction buffer.
	// ie. How many jobs can be queued before things get slow.
	DefaultBufferSize = 1000
)

// Config is the input data to configure the Xtract queue. Fill this out and
// pass it into NewQueue() to create a queue for archive extractions.
type Config struct {
	// Logs are sent to this Logger.
	Logger

	// Size of the extraction channel buffer. Default=1000.
	// Use -1 for unbuffered channel. Not recommend.
	BuffSize int
	// Number of concurrent extractions allowed.
	Parallel int
	// FileWorkers controls how many files within a single archive are extracted
	// concurrently. Only effective for random-access formats (ZIP, 7z, ASAR).
	// Streaming formats ignore this. 0 or 1 = sequential (current behavior).
	// Total concurrent I/O = Parallel * FileWorkers.
	FileWorkers int
	// FileMode is the mode passed to open for extracted files. Umask still
	// applies. Zero uses DefaultFileMode. Setuid, setgid, and sticky are
	// discarded. Archive execute bits are kept only when the Xtract or XFile
	// sets PreserveExec or PreserveMode.
	FileMode os.FileMode
	// DirMode is the mode for extracted directories. Umask still applies.
	// Zero uses DefaultDirMode. Setuid, setgid, and sticky are discarded.
	DirMode os.FileMode
	// When true, if extractions would overwrite the final folder,
	// a suffix is added instead. ie. .1, .2, .3, etc.
	// Default is false because a misconfiguration may fill your disk.
	TryNames bool
	// DisableSparse writes zero bytes instead of holes for every job in the
	// queue. Off, a run of 32 KiB of zeros is stored as a hole.
	DisableSparse bool
	// The suffix used for temporary folders and to brand cross-device copy
	// siblings as a known extra extension (e.g. movie.mkv.xtractr_partial).
	// Empty uses DefaultSuffix.
	Suffix string
	// MaxBytes is the default per top-level-archive uncompressed-byte cap.
	// Extras share the tighter leftover in that folder. 0 means unlimited.
	// Used when Xtract.MaxBytes is 0.
	MaxBytes uint64
	// MaxFiles is the default per top-level-archive file/dir/symlink cap.
	// Extras share the tighter leftover in that folder. 0 means unlimited.
	// Used when Xtract.MaxFiles is 0.
	MaxFiles int
	// MaxRatio is the default per-archive totalWritten / archive compressed size.
	// Extras keep the parent size. Intermediate archives this tracker wrote are
	// left out of the numerator when extracted. 0 means unlimited.
	// Used when Xtract.MaxRatio is 0.
	MaxRatio float64
	// MaxNested is the default maximum archives extracted from one source folder's
	// extras pass. 0 or negative means unlimited. Used when Xtract.MaxNested is 0.
	MaxNested int
	// ExtrasMaxDepth is the default extras-pass walk depth. 0 means unlimited.
	// Used when Xtract.ExtrasMaxDepth is 0. Negative also means unlimited.
	// 0 is the search root; 2 is two subfolders.
	ExtrasMaxDepth int
}

// Logger allows this library to write logs.
// Use this to capture them in your own flow.
type Logger interface {
	Printf(format string, v ...any)
	Debugf(format string, v ...any)
}

// Xtractr is what you get from NewQueue(). This is the main app struct.
// Use this struct to call Xtractr.Extract() to queue an extraction.
type Xtractr struct {
	config *Config
	queue  chan *Xtract
	done   chan struct{}
}

// NewQueue returns a new Xtractr Queue you can send Xtract jobs into.
// This is where to start if you're creating an extractor queue.
// You must provide a Logger in the config, everything else is optional.
func NewQueue(config *Config) *Xtractr {
	app := parseConfig(config)

	err := app.Start()
	if err != nil {
		panic(err)
	}

	return app
}

// Start restarts the queue. This can be called only after you call Stop().
func (x *Xtractr) Start() error {
	if x.queue != nil {
		// This happens if you call Start() without calling Stop() first.
		return ErrQueueRunning
	}

	if x.config == nil {
		// This happens if you call Start() on an *Xtractr without NewQueue().
		return ErrNoConfig
	}

	if x.config.Logger == nil {
		// This happens if you forget a *Logger.
		return ErrNoLogger
	}

	x.queue = make(chan *Xtract, x.config.BuffSize)

	for range x.config.Parallel {
		go x.processQueue()
	}

	return nil
}

// parseConfig verifies sane config data and returns the Xtractr struct.
func parseConfig(config *Config) *Xtractr {
	config.FileMode = permMode(config.FileMode, DefaultFileMode)
	config.DirMode = permMode(config.DirMode, DefaultDirMode)

	if config.Parallel < 1 {
		config.Parallel = 1
	}

	if config.FileWorkers < 1 {
		config.FileWorkers = 1
	}

	if config.BuffSize == 0 {
		config.BuffSize = DefaultBufferSize
	} else if config.BuffSize < 0 {
		config.BuffSize = 0
	}

	if config.Suffix == "" {
		config.Suffix = DefaultSuffix
	}

	if config.Logger == nil {
		config.Logger = NoLogger()
	}

	return &Xtractr{
		config: config,
		done:   make(chan struct{}),
	}
}

// Stop shuts down the extractor routines. Call this to shut things down.
func (x *Xtractr) Stop() {
	if x.queue == nil {
		return
	}

	close(x.queue)

	// Wait until all running extractions are done.
	for range x.config.Parallel {
		<-x.done
	}

	x.queue = nil
}
