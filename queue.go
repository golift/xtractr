package xtractr

/* This file contains methods that support the extract queuing system. */

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Xtract defines the queue input data: data needed to extract files in a path.
// Fill this out to create a queued extraction and pass it into Xtractr.Extract().
// If a CBFunction is provided it runs when the queued extract begins w/ Response.Done=false.
// The CBFunction is called again when the extraction finishes w/ Response.Done=true.
// The CBFunction channel works the exact same way, except it's a channel instead of a blocking function.
type Xtract struct {
	// Folder path and filters describing where and how to find archives.
	Filter

	// Unused in this app; exposed for calling library.
	Name string
	// Archive password. Only supported with RAR and 7zip files. Prepended to Passwords.
	Password string
	// Archive passwords (try multiple). Only supported with RAR and 7zip files.
	Passwords []string
	// Set DisableRecursion to true if you want to avoid extracting archives inside archives.
	DisableRecursion bool
	// Set RecurseISO to true if you want to recursively extract archives in ISO files.
	// If ISOs and other archives are found, none will not extract recursively if this is false.
	RecurseISO bool
	// Folder to extract data. Default is same level as SearchPath with a suffix.
	ExtractTo string
	// Leave files in temporary folder? false=move files back to Filter.Path
	// Moving files back will cause the "extracted files" returned to only contain top-level items.
	TempFolder bool
	// Delete Archives after successful extraction? Be careful.
	DeleteOrig bool
	// Create a log (.txt) file of the extraction information.
	LogFile bool
	// PreserveExec keeps archive execute bits for each class FileMode already
	// grants. Off, Config.FileMode is the mode passed to open. Umask still applies.
	PreserveExec bool
	// PreserveMode writes files and folders with the permissions stored in the
	// archive, and is for callers that would otherwise run tar or unzip. Umask
	// still applies. FileMode and DirMode are used for a member with none. The
	// owner can always read a new file, and use a new folder that has a mode in
	// the archive. Setuid, setgid, and sticky are discarded. OutputDir and folders
	// that already exist are not changed, and a file that already exists gets the
	// archive's permissions, less umask. PreserveExec has no effect when this is set.
	PreserveMode bool
	// Callback Function, runs twice per queued item.
	CBFunction func(*Response)
	// Callback Channel, msg sent twice per queued item.
	CBChannel chan *Response
	// Progress is called periodically during file extraction.
	// Contains info about the progress of the extraction.
	// This is not called if an Updates channel is also provided.
	// Shared by all archive file extractions that occur with this Xtract.
	Progress func(Progress)
	// If an Updates channel is provided, all Progress updates are sent to it.
	// Contains info about the progress of the extraction.
	// Shared by all archive file extractions that occur with this Xtract.
	Updates chan Progress
	// SkipExtensions omits files and links with these final extensions and
	// continues extracting other members. Matching ignores case and an optional
	// leading dot. An empty list skips nothing. Directories are unaffected.
	SkipExtensions []string
	// MaxBytes is the maximum uncompressed bytes written for one top-level
	// archive. Extras in that folder share the tighter leftover among those
	// archives. 0 means unlimited; when 0, Config.MaxBytes is used.
	// Standalone XFile remains per-archive.
	MaxBytes uint64
	// MaxFiles is the maximum files, directories, and symlinks created for
	// one top-level archive (extras share the tighter leftover). 0 means
	// unlimited; when 0, Config.MaxFiles is used. Standalone XFile remains
	// per-archive.
	MaxFiles int
	// MaxRatio is totalWritten / that archive's compressed size. Extras keep
	// the parent size (child sizes are not added) and share the tighter
	// leftover. An intermediate archive this tracker already wrote is left
	// out of the numerator while it is extracted; MaxBytes still counts it.
	// The extra still has to fit every sibling budget after that omission.
	// 0 means unlimited; when 0, Config.MaxRatio is used.
	// Standalone XFile remains per-archive.
	MaxRatio float64
	// MaxNested is the maximum archives extracted from one source folder's
	// output (one extras pass). 0 means unlimited; when 0, Config.MaxNested
	// is used. Negative also means unlimited. Not a job-wide total across
	// decompressFolders, and not a second-round nesting budget.
	MaxNested int
	// ExtrasMaxDepth is how deep the extras pass walks extract output.
	// 0 means unlimited; when 0, Config.ExtrasMaxDepth is used. Negative
	// also means unlimited. Distinct from Filter.MaxDepth (initial search).
	ExtrasMaxDepth int
	// APEOpts selects the container and compression for an APE CUE split.
	APEOpts APEOpts
}

// SkippedFile names a member omitted by SkipExtensions, including a tar
// hard link whose target was skipped.
type SkippedFile struct {
	Archive string // Source path as opened, including the temporary path for a nested archive.
	Path    string // Member path relative to the extraction directory.
}

// Response is sent to the call-back function. The first CBFunction call is just
// a notification that the extraction has started. You can determine it's the first
// call by checking Response.Done. false = started, true = finished. When done=false
// the only other meaningful data provided is the re.Archives, re.Output and re.Queue.
type Response struct {
	// Done is false on the start notification and true on the single finished
	// callback. Only the finished callback carries the full result below.
	Done bool
	// Size is the total uncompressed bytes written to disk across all archives,
	// including Extras. Only set when Done is true.
	Size uint64
	// Output is the temporary folder files were extracted into (Path+Suffix,
	// rebased onto ExtractTo when set). When TempFolder is true it is updated
	// to the final renamed folder; when TempFolder is false its contents are
	// moved out and the folder removed, so it is empty by the time Done is true.
	Output string
	// Queued is how many extractions are still waiting in the queue at the
	// moment this response is sent. Useful for progress display.
	Queued int
	// Started is when extraction of this item began.
	Started time.Time
	// Elapsed is how long the extraction took. Only set when Done is true.
	Elapsed time.Duration
	// Extras are archives found inside an extracted archive and also extracted
	// (skipped when DisableRecursion is true).
	Extras ArchiveList
	// Archives are the archives found in the search path and extracted.
	Archives ArchiveList
	// NewFiles lists the final paths of files that were moved into place.
	// Only set when Done is true.
	NewFiles []string
	// Refused lists files that were extracted but not moved into the final
	// path because the destination was already occupied. The occupying file
	// may have arrived with the download; it was kept. A refusal alone does
	// not set an error. The same logical file can appear twice (with different
	// Src paths) if it is refused during the squash move and again during the
	// final folder move; consumers should dedupe by Dest.
	Refused []RefusedFile
	// Skipped lists filtered members, including those from nested archives.
	Skipped []SkippedFile
	// Retained lists source paths protected from DeleteOrig by the filter,
	// including sibling volumes and the parents of fully skipped archives.
	// It is populated even when the caller handles deletion itself.
	Retained []string
	// FinalDests maps each input folder that produced a completed final move
	// to the directory its files were moved into. The key is the per-folder
	// X.Path (a key of Archives), so a caller can correlate each destination
	// — and each Refused entry — back to the folder that produced it.
	// A folder is omitted until its move completes without error (in-progress
	// callbacks, and any move that returned an error). When TempFolder is true
	// the whole output tree is renamed once, so this map has a single entry
	// keyed by the original search Path. Dest is recorded even when NewFiles
	// is empty (every destination already occupied, or a no-op squash).
	FinalDests map[string]string
	// SkipOnRecursion lists paths that extractors copied into output (e.g. CUE sheet)
	// and must not be re-extracted when recursing. Other files (e.g. CUE from a RAR) are still extracted.
	SkipOnRecursion []string
	// Error encountered, only when done=true.
	Error error
	// Copied from input data.
	X *Xtract
	// budgets are per top-level archive trackers in this folder.
	budgets []*progressTracker
	// budget is the extras tracker: the tighter leftover among budgets.
	budget *progressTracker
	// Only successfully deleted paths can be dropped from the final move.
	deleted []string
}

// Extract is how external code begins an extraction process against a path.
// To add an item to the extraction queue, create an Xtract struct with the
// search path set and pass it to this method. The current queue size is returned.
func (x *Xtractr) Extract(extract *Xtract) (int, error) {
	if x.queue == nil {
		return -1, ErrQueueStopped
	}

	queueSize := len(x.queue) + 1
	x.queue <- extract // goes to processQueue()

	return queueSize, nil
}

// processQueue runs in a go routine, 'x.Parallel' times,
// and watches for things to extract.
func (x *Xtractr) processQueue() {
	for ex := range x.queue { // extractions come from Extract()
		x.extract(ex)
	}

	x.done <- struct{}{}
}

// extract is where the real work begins and files get extracted.
// This is fired off from processQueue() in a go routine.
func (x *Xtractr) extract(ext *Xtract) {
	resp := &Response{
		X:        ext,
		Started:  time.Now(),
		Output:   strings.TrimRight(ext.Path, `/\`) + x.config.Suffix, // tmp folder.
		Archives: FindCompressedFiles(ext.Filter),
		Queued:   len(x.queue),
	}

	if ext.ExtractTo != "" {
		resp.Output = filepath.Join(ext.ExtractTo, filepath.Base(resp.Output))
	}

	if len(resp.Archives) < 1 { // no archives to xtract, bail out.
		x.finishExtract(resp, ErrNoCompressedFiles)

		return
	}

	if ext.CBFunction != nil {
		ext.CBFunction(resp) // This lets the calling function know we've started.
	}

	if ext.CBChannel != nil {
		ext.CBChannel <- resp // This lets the calling function know we've started.
	}

	// Create another pointer to avoid race conditions in the callbacks above.
	resp2 := &Response{
		X:        ext,
		Started:  resp.Started,
		Output:   resp.Output,
		Archives: make(ArchiveList),
		Extras:   make(ArchiveList),
	}

	for k, v := range resp.Archives {
		resp2.Archives[k] = append(resp2.Archives[k], v...)
	}

	// e.log("Starting: %d archives - %v", len(resp.Archives), ex.SearchPath)
	x.finishExtract(resp2, x.decompressFolders(resp2))
}

// decompressFolders extracts each folder individually,
// or the extracted files may be copied back to where they were extracted from.
// If the extracted data is not being copied back, then the tempDir (output) paths match the input paths.
func (x *Xtractr) decompressFolders(resp *Response) error {
	allArchives := make(ArchiveList)

	for subDir := range resp.Archives {
		output := resp.Output
		if resp.X.TempFolder {
			// If we keep the temp folder, then use elaborate extraction paths.
			output = filepath.Join(resp.Output, strings.TrimPrefix(subDir, resp.X.Path))
		}

		subResp := folderResponse(resp, subDir, output)

		err := x.decompressFiles(subResp)
		resp.NewFiles = append(resp.NewFiles, subResp.NewFiles...)
		resp.Refused = append(resp.Refused, subResp.Refused...)
		resp.Skipped = append(resp.Skipped, subResp.Skipped...)
		resp.Retained = append(resp.Retained, subResp.Retained...)
		resp.deleted = append(resp.deleted, subResp.deleted...)
		resp.Size += subResp.Size
		mergeFinalDests(resp, subResp)

		if err != nil {
			return err
		}

		for k, v := range subResp.Extras {
			resp.Extras[k] = append(resp.Extras[k], v...)
		}

		for k, v := range subResp.Archives {
			allArchives[k] = append(allArchives[k], v...)
		}
	}

	resp.Archives = allArchives

	return nil
}

// folderResponse is one source folder's extract. The queued job is copied so a
// later field, such as PreserveExec, is not dropped on this pass.
func folderResponse(resp *Response, subDir, output string) *Response {
	return &Response{
		X: &Xtract{
			Filter: Filter{
				Path:          subDir,
				ExcludeSuffix: resp.X.ExcludeSuffix,
				AllowSymlinks: resp.X.AllowSymlinks,
			},
			Name:             resp.X.Name,
			Password:         resp.X.Password,
			Passwords:        resp.X.Passwords,
			DisableRecursion: resp.X.DisableRecursion,
			RecurseISO:       resp.X.RecurseISO,
			ExtractTo:        resp.X.ExtractTo,
			DeleteOrig:       resp.X.DeleteOrig,
			TempFolder:       resp.X.TempFolder,
			LogFile:          resp.X.LogFile,
			PreserveExec:     resp.X.PreserveExec,
			PreserveMode:     resp.X.PreserveMode,
			SkipExtensions:   resp.X.SkipExtensions,
			Updates:          resp.X.Updates,
			Progress:         resp.X.Progress,
			MaxBytes:         resp.X.MaxBytes,
			MaxFiles:         resp.X.MaxFiles,
			MaxRatio:         resp.X.MaxRatio,
			MaxNested:        resp.X.MaxNested,
			ExtrasMaxDepth:   resp.X.ExtrasMaxDepth,
			APEOpts:          resp.X.APEOpts,
		},
		Started:  resp.Started,
		Output:   output,
		Archives: ArchiveList{subDir: resp.Archives[subDir]},
	}
}

func (x *Xtractr) finishExtract(resp *Response, err error) {
	if resp.X.TempFolder {
		x.cleanTempFolder(resp)
	}

	resp.Error = err
	resp.Elapsed = time.Since(resp.Started)
	resp.Done = true
	resp.Queued = len(x.queue)

	if resp.X.CBFunction != nil {
		resp.X.CBFunction(resp) // This lets the calling function know we've finished.
	}

	if resp.X.CBChannel != nil {
		resp.X.CBChannel <- resp // This lets the calling function know we've finished.
	}

	if resp.X.CBChannel != nil || resp.X.CBFunction != nil {
		return
	}

	// Only print a message if there is no callback function. Allows apps to print their own messages.
	if err != nil {
		x.config.Printf("Error Extracting: %s (%v elapsed): %v", resp.X.Path, resp.Elapsed, err)
		return
	}

	x.config.Printf("Finished Extracting: %s (%v elapsed, queue size: %d)", resp.X.Path, resp.Elapsed, resp.Queued)
}

// weExtractedAnISO makes sure we do not recurse into an ISO file.
// .iso and .img both count: a folder search and a direct extract use the same disc reader.
// If an iso was found in the same directory as other archives,
// it will prevent the other archives from extracting recursively.
func weExtractedAnISO(resp *Response) bool {
	for _, archives := range resp.Archives {
		for _, archive := range archives {
			lower := strings.ToLower(archive)
			if strings.HasSuffix(lower, ".iso") || strings.HasSuffix(lower, ".img") {
				return true
			}
		}
	}

	return false
}

// decompressFiles runs after we find and verify archives exist.
// This extracts everything in the search path then (optionally)
// checks the output path for more archives that were just decompressed.
func (x *Xtractr) decompressFiles(resp *Response) error {
	outputs, err := x.decompressArchives(resp)
	if err != nil {
		return err
	}

	if resp.X.DisableRecursion || (!resp.X.RecurseISO && weExtractedAnISO(resp)) {
		return x.cleanupProcessedArchives(resp)
	}

	// Now do it again with the output folder. extrasFilter.Accept skips
	// extractor-copied paths and duplicate device+inode aliases so they
	// do not consume MaxArchives.
	resp.Extras = FindCompressedFiles(x.extrasFilter(resp))

	err = x.checkExtrasLimit(resp)
	if err != nil {
		x.DeleteFiles(resp.Output)
		return err
	}

	nre := &Response{
		X: &Xtract{
			Password:       resp.X.Password,
			Passwords:      resp.X.Passwords,
			Progress:       resp.X.Progress,
			Updates:        resp.X.Updates,
			MaxBytes:       resp.X.MaxBytes,
			MaxFiles:       resp.X.MaxFiles,
			MaxRatio:       resp.X.MaxRatio,
			MaxNested:      resp.X.MaxNested,
			ExtrasMaxDepth: resp.X.ExtrasMaxDepth,
			APEOpts:        resp.X.APEOpts,
			PreserveExec:   resp.X.PreserveExec,
			PreserveMode:   resp.X.PreserveMode,
			SkipExtensions: resp.X.SkipExtensions,
		},
		Started:  resp.Started,
		Output:   resp.Output,
		Archives: resp.Extras,
		budget:   x.extrasBudget(resp),
		budgets:  resp.budgets,
	}
	_, err = x.decompressArchives(nre)
	// Combine the new Response with the existing response.
	resp.Extras = nre.Archives
	resp.Size += nre.Size
	resp.Refused = append(resp.Refused, nre.Refused...)
	resp.Skipped = append(resp.Skipped, nre.Skipped...)
	resp.retainNested(outputs, nre.Retained)

	if nre.NewFiles != nil {
		resp.NewFiles = append(resp.NewFiles, nre.NewFiles...)
	}

	if err != nil {
		return err
	}

	return x.cleanupProcessedArchives(resp)
}

// archiveOutput ties the first pass's output paths to their source volumes
// until the extras pass tells us which nested archives must survive.
type archiveOutput struct {
	sources []string
	files   []string
}

func (resp *Response) retainNested(outputs []archiveOutput, retained []string) {
	if len(retained) == 0 {
		return
	}

	keep := make(map[string]struct{}, len(retained))
	for _, path := range retained {
		keep[filepath.Clean(path)] = struct{}{}
	}

	for _, output := range outputs {
		for _, file := range output.files {
			if _, ok := keep[file]; ok {
				retained = append(retained, output.sources...)
				break
			}
		}
	}

	resp.Retained = mergeUnique(resp.Retained, retained)
}

func (x *Xtractr) decompressArchives(resp *Response) ([]archiveOutput, error) {
	var outputs []archiveOutput

	for parentDir, archives := range resp.Archives {
		allArchives := []string{}

		for _, archive := range archives {
			before, copied := len(resp.Skipped), len(resp.SkipOnRecursion)
			bytes, files, archives, err := x.processArchive(archive, resp)
			// Make sure these get added even with an error.
			if resp.Size += bytes; files != nil {
				// Store paths under this output folder. Tar's list is header
				// names; nested extracts share resp.Output, and a later move of
				// a parent temp folder cannot guess which child those names
				// belong to unless they already include the output path.
				files = resolveExtractPaths(resp.Output, files)
				resp.NewFiles = append(resp.NewFiles, files...)
			}

			allArchives = append(allArchives, archives...)

			if err != nil {
				return nil, err
			}

			if len(resp.Skipped) > before && !hasExtractedFile(files, resp.SkipOnRecursion[copied:]) {
				resp.Retained = append(resp.Retained, archives...)
			}

			if len(resp.X.SkipExtensions) != 0 && !resp.X.DisableRecursion && resp.budget == nil {
				outputs = append(outputs, archiveOutput{sources: archives, files: files})
			}
		}

		resp.Archives[parentDir] = allArchives
	}

	return outputs, nil
}

// Ignore directories, symlinks and copied metadata such as CUE sheets and album art.
// A regular file counts even if it is empty.
func hasExtractedFile(files, copied []string) bool {
	for _, file := range withoutPaths(files, copied) {
		info, err := os.Lstat(file)
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}

	return false
}

// A move to an archive-named path strips its suffix, even for a directory.
// Only suppress the CUE copy when the original will remain beside the tracks.
func (job *Xtract) keepCueInPlace(filename string) bool {
	return !job.TempFolder && !job.DeleteOrig && !IsArchiveFile(job.Path) &&
		filepath.Dir(filename) == filepath.Clean(job.Path)
}

// processArchive extracts one archive at a time.
// Returns list of archive files extracted, size of data written and files written.
func (x *Xtractr) processArchive(filename string, resp *Response) (uint64, []string, []string, error) {
	err := os.MkdirAll(resp.Output, permMode(x.config.DirMode, DefaultDirMode))
	if err != nil {
		return 0, nil, nil, NewExtractError(
			fmt.Errorf("making output dir: %w", err),
			filename, resp.Output, 0, "directory",
		)
	}

	x.config.Debugf("Extracting File: %v to %v", filename, resp.Output)

	// Top-level archives each get a full cap. Only extras consult every
	// sibling: resp.budget is set for that pass, and resp.budgets is the
	// parent list. Including peers on the top-level pass would make the
	// second archive fit inside the first.
	var peers []*progressTracker
	if resp.budget != nil {
		peers = resp.budgets
	}

	xFile := &XFile{
		APEOpts:        resp.X.APEOpts,
		FilePath:       filename,
		keepCueInPlace: resp.X.keepCueInPlace(filename),
		OutputDir:      resp.Output,
		FileMode:       x.config.FileMode,
		DirMode:        x.config.DirMode,
		PreserveExec:   resp.X.PreserveExec,
		PreserveMode:   resp.X.PreserveMode,
		SkipExtensions: resp.X.SkipExtensions,
		DisableSparse:  x.config.DisableSparse,
		Suffix:         x.config.Suffix,
		Passwords:      resp.X.Passwords,
		Password:       resp.X.Password,
		FileWorkers:    x.config.FileWorkers,
		MaxBytes:       pick(resp.X.MaxBytes, x.config.MaxBytes),
		MaxFiles:       pick(resp.X.MaxFiles, x.config.MaxFiles),
		MaxRatio:       pick(resp.X.MaxRatio, x.config.MaxRatio),
		AllowSymlinks:  resp.X.AllowSymlinks,
		log:            x.config.Logger,
		Updates:        resp.X.Updates,
		Progress:       resp.X.Progress,
		prog:           resp.budget,
		ratioPeers:     peers,
	}

	if xFile.prog == nil {
		xFile.prog = newSharedBudget()
		resp.budgets = append(resp.budgets, xFile.prog)
	}

	wroteBefore := xFile.prog.wrote()
	_, files, archives, err := ExtractFile(xFile)
	bytes := xFile.prog.wrote() - wroteBefore

	resp.SkipOnRecursion = append(resp.SkipOnRecursion, xFile.SkipOnRecursion...)

	// Collect refusals before the error check so a failed extract still reports them.
	resp.Refused = append(resp.Refused, xFile.refused...)
	resp.Skipped = append(resp.Skipped, xFile.skipped...)

	if err != nil {
		x.DeleteFiles(resp.Output) // clean up the mess after an error and bail.
		return bytes, files, archives, WrapExtractError(err, xFile, bytes, "")
	}

	return bytes, files, archives, nil
}

func pick[T uint64 | int | float64](vals ...T) T { //nolint:ireturn // numeric union, not an interface.
	var zero T

	for _, val := range vals {
		if val != zero {
			return val
		}
	}

	return zero
}

func (x *Xtractr) extrasBudget(resp *Response) *progressTracker {
	return tighterBudget(
		resp.budgets,
		pick(resp.X.MaxBytes, x.config.MaxBytes),
		pick(resp.X.MaxFiles, x.config.MaxFiles),
		pick(resp.X.MaxRatio, x.config.MaxRatio),
	)
}

func (x *Xtractr) extrasFilter(resp *Response) Filter {
	filter := Filter{
		Path:          resp.Output,
		ExcludeSuffix: resp.X.ExcludeSuffix,
		MaxDepth:      pick(resp.X.ExtrasMaxDepth, x.config.ExtrasMaxDepth),
		Accept:        extrasAccept(resp.SkipOnRecursion),
	}

	if limit := pick(resp.X.MaxNested, x.config.MaxNested); limit > 0 {
		filter.MaxArchives = limit + 1
	}

	return filter
}

// extrasAccept skips extractor-copied paths (e.g. a CUE sheet) and later
// names that share a device+inode with a path already accepted.
func extrasAccept(exclude []string) func(ArchiveCandidate) bool {
	skip := make(map[string]bool, len(exclude))
	for _, p := range exclude {
		skip[filepath.Clean(p)] = true
	}

	// This lives through the extras pass.
	seen := make(map[string]struct{})

	return func(candidate ArchiveCandidate) bool {
		return !skip[filepath.Clean(candidate.Path)] && rememberFile(seen, candidate.Path)
	}
}

// checkExtrasLimit applies MaxNested to this extras list only (one source
// folder, one extras pass). Archives left unextracted inside those extras
// are not counted.
func (x *Xtractr) checkExtrasLimit(resp *Response) error {
	limit := pick(resp.X.MaxNested, x.config.MaxNested)
	if limit <= 0 || resp.Extras.Count() <= limit {
		return nil
	}

	return fmt.Errorf("%w: %d archives (max %d)", ErrMaxNested, resp.Extras.Count(), limit)
}

func (x *Xtractr) cleanupProcessedArchives(resp *Response) error {
	// A directory or tracking log must never turn a fully filtered archive
	// into a candidate for deletion.
	originals := withoutPaths(resp.Archives.List(), resp.Retained)
	if resp.X.LogFile && (resp.Size > 0 || len(resp.Retained) == 0 || len(originals) > 0) {
		x.createLogFile(resp)
	}

	if resp.X.DeleteOrig {
		extras := withoutPaths(resp.Extras.List(), resp.Retained)
		resp.deleted = deleteFiles(x.config, append(originals, extras...)...)
	}

	var err error

	if !resp.X.TempFolder {
		// If TempFolder is false then move the files back to the original location.
		var renamed Renamed

		renamed, err = x.renameExtracted(resp.Output, resp.X.Path, false, moveKnownPaths(resp))
		resp.NewFiles = renamed.NewFiles
		resp.Refused = append(resp.Refused, renamed.Refused...)
		recordFinalDest(resp, resp.X.Path, renamed.Dest)
	}

	if err != nil {
		return err
	}

	files, err := x.GetFileList(resp.X.Path)
	if err != nil {
		return err
	}

	if len(files) == 0 {
		// If the original path is empty, delete it.
		x.DeleteFiles(resp.X.Path)
	}

	return nil
}

func (x *Xtractr) createLogFile(resp *Response) {
	tmpFile := filepath.Join(resp.Output, x.config.Suffix+"."+filepath.Base(resp.X.Path)+".txt")
	resp.NewFiles = append(resp.NewFiles, tmpFile)

	msg := fmt.Appendf(nil, "# %s - this file may be removed with the extracted data\n---\n"+
		"archives:%s\nextras:%v\nfrom_path:%s\ntemp_path:%s\nrelocated:%v\ntime:%v\nfiles:\n  - %v\n",
		x.config.Suffix, resp.Archives, resp.Extras, resp.X.Path, resp.Output, !resp.X.TempFolder, time.Now(),
		strings.Join(resp.NewFiles, "\n  - "))

	err := os.WriteFile(tmpFile, msg, permMode(x.config.FileMode, DefaultFileMode))
	if err != nil {
		resp.NewFiles = resp.NewFiles[:len(resp.NewFiles)-1]

		x.config.Printf("Error: Creating Temporary Tracking File: %v", err)
	}
}

// moveKnownPaths is the extract write list the final move should trust.
// Nested archives are extracted into the same output folder, so NewFiles holds
// both levels. DeleteOrig removes the nested archive members afterwards; those
// paths stay in NewFiles and must not count as files the move failed to see.
func moveKnownPaths(resp *Response) []string {
	if resp == nil {
		return nil
	}

	known := resolveExtractPaths(resp.Output, resp.NewFiles)
	if resp.X == nil || !resp.X.DeleteOrig {
		return known
	}

	return withoutPaths(known, resp.deleted)
}

// getTempFolderFinalName returns the name of the final output folder when stored in the temp folder.
func (x *Xtractr) getTempFolderFinalName(resp *Response) string {
	// If the name is taken, try up to 999 different names.
	const tryNames = 999

	_, err := os.Stat(resp.Output)
	if err != nil {
		return "" // the output folder was deleted?!
	}

	newName := strings.TrimSuffix(strings.TrimRight(resp.Output, `/\`), x.config.Suffix)
	// If the original thing we extracted was an archive (not a dir), remove the suffix from the output folder.
	if IsArchiveFile(resp.X.Name) {
		newName = strings.TrimSuffix(newName, filepath.Ext(newName))
	}

	if IsArchiveFile(newName) { // We do it twice in case of `tar.gz` etc.
		newName = strings.TrimSuffix(newName, filepath.Ext(newName))
	}

	_, err = os.Stat(newName)
	if x.config.TryNames && err == nil {
		for i := range tryNames {
			loopName := newName + fmt.Sprint(".", i)

			_, err = os.Stat(loopName)
			if err != nil {
				return loopName
			}
		}
	}

	_, err = os.Stat(newName)
	if err == nil {
		return "" // it exists already?!
	}

	return newName
}

func (x *Xtractr) cleanTempFolder(resp *Response) {
	newName := x.getTempFolderFinalName(resp)
	if newName == "" {
		return
	}

	renamed, err := x.renameExtracted(resp.Output, newName, false, moveKnownPaths(resp))
	resp.Refused = append(resp.Refused, renamed.Refused...)

	if err != nil {
		x.config.Printf("Error: Renaming Temporary Folder: %v", err)
	} else {
		x.config.Debugf("Renamed Temp Folder: %v -> %v", resp.Output, newName)
		resp.Output = newName
		resp.NewFiles = renamed.NewFiles
		recordFinalDest(resp, resp.X.Path, renamed.Dest)
	}

	files, err := x.GetFileList(resp.X.Path)
	if err != nil {
		x.config.Printf("Error: Reading SearchPath: %v", err)
		return
	}

	if len(files) == 0 {
		// If the original path is empty, delete it.
		x.DeleteFiles(resp.X.Path)
	}
}

// recordFinalDest records a completed move. Empty dir or dest is ignored so a
// failed move (Renamed.Dest == "") never occupies a map slot.
func recordFinalDest(resp *Response, dir, dest string) {
	if resp == nil || dir == "" || dest == "" {
		return
	}

	if resp.FinalDests == nil {
		resp.FinalDests = make(map[string]string)
	}

	resp.FinalDests[dir] = dest
}

func mergeFinalDests(dst, src *Response) {
	if dst == nil || src == nil {
		return
	}

	for dir, dest := range src.FinalDests {
		recordFinalDest(dst, dir, dest)
	}
}
