package cbtcategory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type IncrementalPublishInput struct {
	ApprovalPath   string
	ApprovalSHA256 string
	ActiveSHA256   string
}

type incrementalPublishedReceipt struct {
	BeforeSHA256   string `json:"before_sha256"`
	AfterSHA256    string `json:"after_sha256"`
	SourceSHA256   string `json:"source_sha256"`
	ManifestSHA256 string `json:"manifest_sha256"`
	ApprovalSHA256 string `json:"approval_sha256"`
}

type IncrementalSwitchReport struct {
	Applied      bool   `json:"applied"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
	Backup       string `json:"backup"`
	ReviewRows   int    `json:"review_rows"`
	RemovedRows  int    `json:"removed_rows"`
}

func PublishIncremental(dir string, input IncrementalPublishInput, apply bool) (out IncrementalSwitchReport, err error) {
	if strings.TrimSpace(dir) == "" || !validReleaseHash(input.ActiveSHA256) ||
		!validReleaseHash(input.ApprovalSHA256) || strings.TrimSpace(input.ApprovalPath) == "" {
		return out, errors.New("incremental publish requires expected active SHA256, approval path and approval SHA256")
	}
	runLock, err := LockFile(filepath.Join(dir, "llm-review-run.lock"))
	if err != nil {
		return out, err
	}
	defer runLock.Close()
	lock, err := lockUpdate(filepath.Join(dir, "update.lock"))
	if err != nil {
		return out, err
	}
	defer lock.Close()
	if err := ensureIncrementalManaged(dir); err != nil {
		return out, err
	}
	if err := ensureNoIncrementalPending(dir); err != nil {
		return out, err
	}
	if err := verifyIncrementalReceipts(dir); err != nil {
		return out, err
	}
	active, activeRaw, source, manifest, manifestHash, err := loadIncrementalPlanLocked(dir)
	if err != nil {
		return out, err
	}
	if manifest.NoOp {
		return out, errors.New("official CBT dictionary is unchanged; incremental publish is not required")
	}
	if manifest.ActiveSHA256 != input.ActiveSHA256 {
		return out, errors.New("publish active SHA256 does not match the frozen plan")
	}
	candidateRaw, err := readIncrementalFile(filepath.Join(dir, incrementalCandidateFile))
	if err != nil {
		return out, errors.New("incremental candidate is unavailable; run assemble again")
	}
	candidateHash := incrementalHash(candidateRaw)
	var candidate snapshot
	if json.Unmarshal(candidateRaw, &candidate) != nil {
		return out, errors.New("incremental candidate JSON is invalid")
	}
	reviewRaw, err := readIncrementalFile(filepath.Join(dir, incrementalReviewFile))
	if err != nil {
		return out, errors.New("incremental review is unavailable; run assemble again")
	}
	reviewHash := incrementalHash(reviewRaw)
	var review incrementalReview
	if json.Unmarshal(reviewRaw, &review) != nil ||
		review.ActiveSHA256 != manifest.ActiveSHA256 || review.SourceSHA256 != manifest.SourceSHA256 ||
		review.ManifestSHA256 != manifestHash || review.CandidateSHA256 != candidateHash {
		return out, errors.New("incremental review hash binding does not match current candidate")
	}
	if len(review.Rows) != len(manifest.Rows) || len(review.RemovedRows) != len(manifest.RemovedIDs) {
		return out, errors.New("incremental review does not include every enabled delta and removed category row")
	}
	candidates, deferred, err := loadIncrementalBuildState(dir, manifest.ActiveSHA256, manifest.SourceSHA256, manifestHash, manifest)
	if err != nil {
		return out, err
	}
	remaining, _ := remainingIncrementalRows(manifest, candidates, deferred)
	if len(remaining) != 0 {
		return out, errors.New("incremental review cannot be published while translation rows remain")
	}
	manifestRows := make(map[string]incrementalRow, len(manifest.Rows))
	for _, row := range manifest.Rows {
		manifestRows[row.ID] = row
	}
	seenReview := make(map[string]bool, len(review.Rows))
	for _, reviewRow := range review.Rows {
		row, ok := manifestRows[reviewRow.ID]
		item, found := candidate.Categories[reviewRow.ID]
		if !ok || !found || seenReview[reviewRow.ID] ||
			reviewRow.Kind != row.Kind || !slices.Equal(reviewRow.Path, row.Path) ||
			reviewRow.Source != row.Source || reviewRow.SourceSHA256 != row.SourceSHA256 ||
			reviewRow.Original != row.Original {
			return out, fmt.Errorf("incremental review row does not match its manifest: %s", reviewRow.ID)
		}
		seenReview[reviewRow.ID] = true
		expectedOrigin, expectedLabel := row.Origin, row.Label
		if row.NeedsTranslation {
			if translated, ok := candidates.Rows[row.ID]; ok {
				expectedOrigin, expectedLabel = "llm", translated.Label
			} else if deferred.Rows[row.ID] == row.SourceSHA256 {
				expectedOrigin, expectedLabel = "deferred_english", item.Name
			} else {
				return out, fmt.Errorf("incremental review has no durable outcome for %s", row.ID)
			}
		} else if row.Origin == "existing" {
			expectedLabel = row.ExistingLabel
		}
		fallback := expectedOrigin == "deferred_english" ||
			((expectedOrigin == "existing" || expectedOrigin == "llm") && (expectedLabel == "" || expectedLabel == item.Name))
		if fallback {
			expectedLabel = item.Name
		}
		if reviewRow.Origin != expectedOrigin || reviewRow.Candidate != expectedLabel ||
			reviewRow.FallbackEnglish != fallback {
			return out, fmt.Errorf("incremental review label or provenance mismatch: %s", row.ID)
		}
		if fallback {
			if item.Zh != "" && item.Zh != item.Name {
				return out, fmt.Errorf("incremental English fallback candidate is inconsistent: %s", row.ID)
			}
		} else if item.Zh != expectedLabel {
			return out, fmt.Errorf("incremental candidate label differs from review: %s", row.ID)
		}
	}
	removedIDs := make(map[string]bool, len(manifest.RemovedIDs))
	for _, id := range manifest.RemovedIDs {
		removedIDs[id] = true
	}
	seenRemoved := make(map[string]bool, len(review.RemovedRows))
	for _, reviewRow := range review.RemovedRows {
		old, exists := active.Categories[reviewRow.ID]
		if !exists || !removedIDs[reviewRow.ID] || seenRemoved[reviewRow.ID] ||
			candidate.Categories[reviewRow.ID].ID != "" ||
			!slices.Equal(reviewRow.Path, old.Path) ||
			reviewRow.Source != reviewSource(old.Path, true) ||
			reviewRow.SourceSHA256 != sourceHash(reviewRow.Source) ||
			reviewRow.Original != old.Name || reviewRow.ExistingLabel != old.Zh {
			return out, fmt.Errorf("incremental removed-category review mismatch: %s", reviewRow.ID)
		}
		seenRemoved[reviewRow.ID] = true
	}
	if len(seenRemoved) != len(removedIDs) {
		return out, errors.New("incremental review omitted one or more removed categories")
	}
	if err := validateIncrementalCandidateIdentity(active, source, candidate, manifest); err != nil {
		return out, err
	}

	approvalRaw, err := readIncrementalFile(input.ApprovalPath)
	if err != nil || incrementalHash(approvalRaw) != input.ApprovalSHA256 {
		return out, errors.New("incremental approval file hash mismatch or unreadable")
	}
	var approval incrementalApproval
	if json.Unmarshal(approvalRaw, &approval) != nil ||
		strings.TrimSpace(approval.Reviewer) == "" ||
		approval.ActiveSHA256 != manifest.ActiveSHA256 ||
		approval.SourceSHA256 != manifest.SourceSHA256 ||
		approval.ManifestSHA256 != manifestHash ||
		approval.CandidateSHA256 != candidateHash ||
		approval.ReviewSHA256 != reviewHash ||
		len(approval.Rows) != len(review.Rows) ||
		len(approval.RemovedRows) != len(review.RemovedRows) {
		return out, errors.New("incremental approval is incomplete or bound to stale evidence")
	}
	judgments := make(map[string]incrementalApprovalRow, len(approval.Rows))
	for _, judgment := range approval.Rows {
		if !idPattern.MatchString(judgment.ID) || !validReleaseHash(judgment.SourceSHA256) ||
			judgments[judgment.ID].ID != "" || !judgment.Accepted {
			return out, errors.New("incremental approval has a missing, duplicate or rejected judgment")
		}
		judgments[judgment.ID] = judgment
	}
	for _, row := range review.Rows {
		judgment, ok := judgments[row.ID]
		if !ok || judgment.SourceSHA256 != row.SourceSHA256 {
			return out, fmt.Errorf("incremental approval row missing or stale: %s", row.ID)
		}
		item, found := candidate.Categories[row.ID]
		if !found || item.Name != row.Original || !slices.Equal(item.Path, row.Path) ||
			row.Source != reviewSource(row.Path, true) || row.SourceSHA256 != sourceHash(row.Source) {
			return out, fmt.Errorf("incremental review identity mismatch: %s", row.ID)
		}
		if row.FallbackEnglish {
			if !judgment.AcceptEnglishFallback || judgment.FinalLabel != row.Original {
				return out, fmt.Errorf("English fallback requires explicit acceptance for %s", row.ID)
			}
			if row.Origin != "existing" {
				item.Zh = ""
			}
		} else {
			if judgment.AcceptEnglishFallback {
				return out, fmt.Errorf("unexpected English fallback acceptance for %s", row.ID)
			}
			switch row.Origin {
			case "manual", "glossary":
				if judgment.FinalLabel != row.Candidate || !validIncrementalCandidateLabel(judgment.FinalLabel, item) {
					return out, fmt.Errorf("protected %s label is invalid or changed in approval: %s", row.Origin, row.ID)
				}
			case "existing":
				if judgment.FinalLabel != row.Candidate || !validName(judgment.FinalLabel) ||
					strings.ContainsAny(judgment.FinalLabel, "\r\n|｜") {
					return out, fmt.Errorf("protected existing label is invalid or changed in approval: %s", row.ID)
				}
			case "llm":
				// The reviewer may correct an LLM candidate, but must approve
				// the exact final label that will be published.
				if !validIncrementalCandidateLabel(judgment.FinalLabel, item) {
					return out, fmt.Errorf("invalid final Chinese label for %s", row.ID)
				}
			default:
				return out, fmt.Errorf("unknown incremental review origin for %s", row.ID)
			}
			item.Zh = judgment.FinalLabel
		}
		candidate.Categories[row.ID] = item
		delete(judgments, row.ID)
	}
	if len(judgments) != 0 {
		return out, errors.New("incremental approval contains unreviewed extra rows")
	}
	removedJudgments := make(map[string]incrementalApprovalRemoval, len(approval.RemovedRows))
	for _, judgment := range approval.RemovedRows {
		if !idPattern.MatchString(judgment.ID) || !validReleaseHash(judgment.SourceSHA256) ||
			!judgment.Accepted || removedJudgments[judgment.ID].ID != "" {
			return out, errors.New("incremental approval has a missing, duplicate or rejected removal judgment")
		}
		removedJudgments[judgment.ID] = judgment
	}
	for _, row := range review.RemovedRows {
		judgment, ok := removedJudgments[row.ID]
		if !ok || judgment.SourceSHA256 != row.SourceSHA256 {
			return out, fmt.Errorf("incremental removal approval missing or stale: %s", row.ID)
		}
		delete(removedJudgments, row.ID)
	}
	if len(removedJudgments) != 0 {
		return out, errors.New("incremental approval contains unreviewed extra removals")
	}
	if err := validateIncrementalCandidateIdentity(active, source, candidate, manifest); err != nil {
		return out, err
	}
	finalRaw, finalHash, err := incrementalJSON(candidate)
	if err != nil {
		return out, err
	}
	out = IncrementalSwitchReport{
		BeforeSHA256: manifest.ActiveSHA256, AfterSHA256: finalHash,
		Backup: releaseBackupName(manifest.ActiveSHA256), ReviewRows: len(review.Rows),
		RemovedRows: len(review.RemovedRows),
	}
	if out.BeforeSHA256 == out.AfterSHA256 {
		return out, nil
	}
	if !apply {
		return out, nil
	}
	approvedPath := filepath.Join(dir, incrementalApprovedFile)
	approvedRaw, approvedErr := readIncrementalFile(approvedPath)
	switch {
	case approvedErr == nil:
		if !bytes.Equal(approvedRaw, approvalRaw) {
			return out, errors.New("a different incremental approval receipt already exists; archive and inspect before publishing")
		}
	case errors.Is(approvedErr, os.ErrNotExist):
		if err := writeReleaseBytes(dir, incrementalApprovedFile, approvalRaw); err != nil {
			return out, fmt.Errorf("could not preserve approved incremental evidence: %w", err)
		}
	default:
		return out, approvedErr
	}
	publishedReceipt := incrementalPublishedReceipt{
		BeforeSHA256: manifest.ActiveSHA256, AfterSHA256: finalHash,
		SourceSHA256: manifest.SourceSHA256, ManifestSHA256: manifestHash,
		ApprovalSHA256: input.ApprovalSHA256,
	}
	publishedReceiptRaw, _, err := incrementalJSON(publishedReceipt)
	if err != nil {
		return out, err
	}
	publishedPath := filepath.Join(dir, incrementalPublishedFile)
	existingPublished, publishedErr := readIncrementalFile(publishedPath)
	switch {
	case publishedErr == nil:
		if !bytes.Equal(existingPublished, publishedReceiptRaw) {
			return out, errors.New("a different incremental publish receipt already exists; archive and inspect before publishing")
		}
	case errors.Is(publishedErr, os.ErrNotExist):
		if err := writeReleaseBytes(dir, incrementalPublishedFile, publishedReceiptRaw); err != nil {
			return out, fmt.Errorf("could not preserve incremental publish receipt: %w", err)
		}
	default:
		return out, publishedErr
	}
	if err := switchIncrementalLocked(dir, manifest.ActiveSHA256, activeRaw, finalRaw); err != nil {
		return out, err
	}
	out.Applied = true
	return out, nil
}

func switchIncrementalLocked(dir, expectedActive string, currentRaw, nextRaw []byte) error {
	activePath := filepath.Join(dir, activeFile)
	current, err := readIncrementalFile(activePath)
	if err != nil || incrementalHash(current) != expectedActive {
		return errors.New("current active snapshot hash changed")
	}
	if len(currentRaw) > 0 && !slices.Equal(current, currentRaw) {
		return errors.New("active snapshot bytes changed during incremental publish")
	}
	var target snapshot
	if json.Unmarshal(nextRaw, &target) != nil || !target.Version.valid() ||
		len(target.Categories) == 0 || len(target.Categories) > maxCategories {
		return errors.New("invalid incremental target snapshot")
	}
	if _, err := os.Stat(filepath.Join(dir, llmReleaseManagedFile)); err != nil {
		return errors.New("managed release marker disappeared before active switch")
	}
	backupName := releaseBackupName(expectedActive)
	backupPath := filepath.Join(dir, backupName)
	if previous, err := readIncrementalFile(backupPath); err == nil {
		if !slices.Equal(previous, current) {
			return errors.New("existing content-addressed incremental backup is invalid")
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if err := writeReleaseBytes(dir, backupName, current); err != nil {
		return err
	}
	if err := writeReleaseBytes(dir, activeFile, nextRaw); err != nil {
		return err
	}
	return nil
}

func RollbackIncremental(dir, expectedActive, backupHash string, apply bool) (out IncrementalSwitchReport, err error) {
	if strings.TrimSpace(dir) == "" || !validReleaseHash(expectedActive) || !validReleaseHash(backupHash) {
		return out, errors.New("incremental rollback requires expected active and backup SHA256")
	}
	runLock, err := LockFile(filepath.Join(dir, "llm-review-run.lock"))
	if err != nil {
		return out, err
	}
	defer runLock.Close()
	lock, err := lockUpdate(filepath.Join(dir, "update.lock"))
	if err != nil {
		return out, err
	}
	defer lock.Close()
	if err := ensureIncrementalManaged(dir); err != nil {
		return out, err
	}
	if err := ensureNoIncrementalPending(dir); err != nil {
		return out, err
	}
	current, err := readIncrementalFile(filepath.Join(dir, activeFile))
	if err != nil || incrementalHash(current) != expectedActive {
		return out, errors.New("current active snapshot hash changed before incremental rollback")
	}
	backupName := releaseBackupName(backupHash)
	backupPath := filepath.Join(dir, backupName)
	backup, err := readIncrementalFile(backupPath)
	if err != nil || incrementalHash(backup) != backupHash {
		return out, errors.New("incremental rollback backup missing or hash mismatch")
	}
	if _, err := loadSnapshot(backupPath); err != nil {
		return out, errors.New("incremental rollback backup is not a valid dictionary snapshot")
	}
	out = IncrementalSwitchReport{
		BeforeSHA256: expectedActive, AfterSHA256: backupHash,
		Backup: releaseBackupName(expectedActive),
	}
	if expectedActive == backupHash {
		return out, nil
	}

	// If a current incremental round exists, validate that this rollback targets
	// exactly its pre-publish snapshot before touching active.json. Never apply a
	// rollback and only afterwards discover that its evidence cannot be archived.
	manifestRaw, manifestErr := readIncrementalFile(filepath.Join(dir, incrementalManifestFile))
	archiveRound := false
	if manifestErr == nil {
		var previous incrementalManifest
		var published snapshot
		if json.Unmarshal(manifestRaw, &previous) != nil || json.Unmarshal(current, &published) != nil {
			return out, errors.New("incremental rollback manifest or active snapshot is invalid")
		}
		if previous.ActiveSHA256 != backupHash || previous.SourceVersion != published.Version ||
			!validReleaseHash(previous.SourceSHA256) {
			return out, errors.New("incremental rollback target does not match the current round's pre-publish snapshot")
		}
		publishedRaw, err := readIncrementalFile(filepath.Join(dir, incrementalPublishedFile))
		var receipt incrementalPublishedReceipt
		if err != nil || json.Unmarshal(publishedRaw, &receipt) != nil ||
			receipt.BeforeSHA256 != backupHash || receipt.AfterSHA256 != expectedActive ||
			receipt.SourceSHA256 != previous.SourceSHA256 ||
			receipt.ManifestSHA256 != incrementalHash(manifestRaw) ||
			!validReleaseHash(receipt.ApprovalSHA256) {
			return out, errors.New("incremental rollback publish receipt is missing or invalid")
		}
		approvedRaw, err := readIncrementalFile(filepath.Join(dir, incrementalApprovedFile))
		if err != nil || incrementalHash(approvedRaw) != receipt.ApprovalSHA256 {
			return out, errors.New("incremental rollback approved evidence is missing or invalid")
		}
		archiveRound = true
	} else if !errors.Is(manifestErr, os.ErrNotExist) {
		return out, fmt.Errorf("could not inspect incremental rollback manifest: %w", manifestErr)
	}
	if !apply {
		return out, nil
	}
	if err := switchIncrementalLocked(dir, expectedActive, current, backup); err != nil {
		return out, err
	}
	out.Applied = true
	if archiveRound {
		if err := archiveIncrementalArtifacts(dir, incrementalHash(manifestRaw)); err != nil {
			return out, fmt.Errorf("rollback applied but incremental evidence archival failed: %w", err)
		}
	}
	return out, nil
}
