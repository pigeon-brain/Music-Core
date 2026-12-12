//go:build linux || windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
)

type rootRecoveryFile struct{ id, size, mtime, digest string }

func (s *server) rootRecoverySnapshot(ctx context.Context, job scanJobData) (scanLocalLibrary, map[string]rootRecoveryFile, string, error) {
	var library scanLocalLibrary
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return library, nil, "", err
	}
	defer tx.Rollback(ctx)
	if err = fenceScanRetry(ctx, tx, job.ID, job.Library); err != nil {
		return library, nil, "", err
	}
	library, err = scanLocalReadLibrary(ctx, tx, job.Library, false)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && library.Status != "unavailable" {
		return library, nil, "", rootRecoveryConflict()
	}
	if err != nil {
		return library, nil, "", err
	}
	proof := ""
	if operation := job.operation(); operation.Recovery == "apply" {
		err = tx.QueryRow(ctx, `SELECT coalesce(progress->>'proof','') FROM scan_jobs
WHERE id=$1 AND library_id=$2 AND status='complete' AND progress->>'recovery'='verify'
AND progress->>'eligible'='true'`, operation.VerificationID, job.Library).Scan(&proof)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && len(proof) != 64 {
			return library, nil, "", rootRecoveryConflict()
		}
		if err != nil {
			return library, nil, "", err
		}
	}
	files := make(map[string]rootRecoveryFile)
	rows, err := tx.Query(ctx, `SELECT relative_path,id,size,mtime_ns,content_hash FROM file_assets
WHERE library_id=$1 AND status='available'`, job.Library)
	if err != nil {
		return library, nil, "", err
	}
	for rows.Next() {
		var path string
		var file rootRecoveryFile
		if err = rows.Scan(&path, &file.id, &file.size, &file.mtime, &file.digest); err != nil {
			rows.Close()
			return library, nil, "", err
		}
		files[path] = file
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return library, nil, "", err
	}
	return library, files, proof, tx.Commit(ctx)
}

func (s *server) openReplacementRoot(library scanLocalLibrary) (*scanLocalRoot, error) {
	root, err := filepath.EvalSymlinks(library.Root)
	if err == nil {
		root, err = filepath.Abs(root)
	}
	if err != nil || !standalonePathWithin(library.Root, root) || !standalonePathWithin(root, library.Root) || !s.standaloneRootAllowed(root) {
		return nil, rootRecoveryConflict()
	}
	directory, identity, _, err := standaloneRegistrationRoot(library.Root, root)
	if err != nil {
		return nil, rootRecoveryConflict()
	}
	defer directory.Close()
	if identity == library.Identity {
		return nil, &coreHTTPError{409, "기존 음악 폴더에 다시 접근할 수 있습니다. 다시 스캔해 주세요."}
	}
	replacement, err := openLocalScanRoot(library.Root, identity)
	if err != nil {
		return nil, rootRecoveryConflict()
	}
	return replacement, nil
}

func (s *server) runRootRecovery(ctx context.Context, job scanJobData, progress func(map[string]any) error) (map[string]any, error) {
	operation := job.operation()
	verify := operation.Recovery == "verify"
	if !verify && operation.Recovery != "apply" {
		return nil, rootRecoveryConflict()
	}
	library, expected, proof, err := s.rootRecoverySnapshot(ctx, job)
	if err != nil {
		return nil, err
	}
	report := func(state rootRecoveryProgress) map[string]any {
		return map[string]any{"recovery": operation.Recovery, "verification_id": operation.VerificationID,
			"total": state.total, "matched": state.matched, "mismatched": state.mismatched, "examined": state.matched + state.mismatched}
	}
	if err := progress(report(rootRecoveryProgress{total: len(expected)})); err != nil {
		return nil, err
	}
	fs, read, err := startScanLocalFS(ctx, &s.scanRootOpens, library.Root, scanLocalReadIdle, 3*time.Second,
		func() (*scanLocalRoot, error) { return s.openReplacementRoot(library) },
		func(ctx context.Context, root *scanLocalRoot, announce func(rootRecoveryProgress)) (rootRecoveryReadResult, error) {
			return readRecoveryRoot(ctx, root, library, expected, verify, announce)
		}, func(rootRecoveryReadResult) {}, func(state rootRecoveryProgress) error { return progress(report(state)) })
	if err != nil {
		return nil, err
	}
	defer fs.finish(ctx)
	result := report(read.progress)
	eligible := read.progress.total > 0 && read.progress.total == read.progress.matched
	result["status"], result["eligible"], result["missing"] = "complete", eligible, read.missing
	actual := read.proof
	if verify {
		if eligible {
			result["proof"] = actual
		}
		return result, nil
	}
	if !eligible || actual != proof {
		return nil, rootRecoveryConflict()
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return nil, err
	}
	defer rollbackScanPublication(ctx, tx)
	if err = s.scanLocalFence(ctx, tx, library, job.ID); err != nil {
		return nil, err
	}
	if len(read.changedIDs) > 0 {
		command, err := tx.Exec(ctx, `UPDATE file_assets f SET mtime_ns=v.mtime
FROM unnest($2::varchar[], $3::varchar[]) AS v(id,mtime) WHERE f.library_id=$1 AND f.id=v.id`, library.ID, read.changedIDs, read.changedTimes)
		if err != nil {
			return nil, err
		}
		if command.RowsAffected() != int64(len(read.changedIDs)) {
			return nil, rootRecoveryConflict()
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE libraries SET root_identity=$2,catalog_revision=catalog_revision+1 WHERE id=$1`, library.ID, read.identity); err != nil {
		return nil, err
	}
	// The new root and its reconciliation must survive or roll back together.
	followUp, err := insertQueuedScanJob(ctx, tx, library.ID)
	if err != nil {
		return nil, err
	}
	result["applied"], result["follow_up_scan_id"] = true, followUp.ID
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `UPDATE scan_jobs SET status='complete',finished_at=$2,progress=$3,error=NULL
WHERE id=$1 AND status='running'`, job.ID, playbackStamp(time.Now()), encoded); err != nil {
		return nil, err
	}
	if err := fs.call(ctx, func(root *scanLocalRoot) error {
		if root.validate() != nil || !s.standaloneRootAllowed(root.canonical) {
			return rootRecoveryConflict()
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, s.scanLocalCommit(ctx, tx)
}

type rootRecoveryProgress struct{ total, matched, mismatched int }
type rootRecoveryReadResult struct {
	progress                 rootRecoveryProgress
	missing                  int
	proof, identity          string
	changedIDs, changedTimes []string
}

func readRecoveryRoot(ctx context.Context, root *scanLocalRoot, library scanLocalLibrary, expected map[string]rootRecoveryFile,
	verify bool, announce func(rootRecoveryProgress)) (rootRecoveryReadResult, error) {
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	if err := encoder.Encode([]any{1, library.ID, library.Identity, library.Revision, root.identity}); err != nil {
		return rootRecoveryReadResult{}, err
	}
	total, matched, mismatched := len(expected), 0, 0
	pulse := func() { announce(rootRecoveryProgress{total, matched, mismatched}) }
	ctx = context.WithValue(ctx, scanLocalProgressKey{}, pulse)
	var changedIDs, changedTimes []string
	err := root.walk(ctx, func(file scanLocalFile) error {
		prior, known := expected[file.Relative]
		if !known {
			return nil
		}
		delete(expected, file.Relative)
		same := file.Size == prior.size && len(prior.digest) == 64
		info, err := metadataFileInfo(file.File)
		if err != nil {
			return err
		}
		if size, mtime := scanLocalStat(info); size != file.Size || mtime != file.MtimeNS {
			return rootRecoveryConflict()
		}
		key := artworkFileIdentity(info)
		if same {
			digest, err := hashLocalScanFile(ctx, file)
			if err != nil {
				return err
			}
			after, err := metadataFileInfo(file.File)
			if err != nil {
				return err
			}
			same = digest == prior.digest && reflect.DeepEqual(key, artworkFileIdentity(after))
		}
		if same {
			if err = encoder.Encode([]any{file.Relative, prior.id, prior.digest, key}); err != nil {
				return err
			}
			matched++
			if !verify && file.MtimeNS != prior.mtime {
				changedIDs = append(changedIDs, prior.id)
				changedTimes = append(changedTimes, file.MtimeNS)
			}
		} else {
			mismatched++
		}
		pulse()
		return nil
	})
	if err != nil {
		if errors.Is(err, errOriginalUnavailable) || errors.Is(err, errOriginalChanged) {
			return rootRecoveryReadResult{}, rootRecoveryConflict()
		}
		return rootRecoveryReadResult{}, err
	}
	return rootRecoveryReadResult{
		progress: rootRecoveryProgress{total, matched, mismatched}, missing: len(expected),
		proof: hex.EncodeToString(hash.Sum(nil)), identity: root.identity,
		changedIDs: changedIDs, changedTimes: changedTimes,
	}, nil
}
