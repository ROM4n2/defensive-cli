package run

import "github.com/ROM4n2/defensive-cli/v5/internal/storage"

// The attempt journal does not durably identify which test units executed or
// failed. A targeted/scoped failure, cancellation or crash may contradict an
// impact proof even though its anchor is an older tree. Retire all uncertain
// unit proof and the full-suite graph anchor; without a baseline the next
// impact plan must run the full suite, rather than infer coverage from silence.
func invalidateAttemptImpactEvidence(gitDir, tree string) error {
	path := storage.UnitCachePath(gitDir)
	cache, ok := storage.LoadUnitCache(path)
	if !ok {
		// Missing evidence is fine; damaged regular evidence can be retired.
		// Non-regular paths and filesystem errors keep the journal unsettled.
		if err := discardUnknownFile(path); err != nil {
			return err
		}
	} else {
		kept := make([]storage.FullPassRecord, 0, len(cache.FullEntries))
		for _, entry := range cache.FullEntries {
			if entry.Tree != tree {
				kept = append(kept, entry)
			}
		}
		if len(kept) != len(cache.FullEntries) || len(cache.UnitProofs) != 0 {
			// Other-tree full entries are independent historical facts.
			// Keep recorded failing IDs as hints, but never their old positives.
			cache.FullEntries = kept
			cache.UnitProofs = nil
			if err := storage.SaveUnitCache(path, cache); err != nil {
				return err
			}
		}
	}
	// Even a verified baseline for the attempted tree can be contradicted.
	// With unknown scope we cannot trust a different-tree anchor to stand in
	// for unselected tests either. Remove it before clearing the intent.
	return discardUnknownFile(storage.ImpactBaselinePath(gitDir))
}
