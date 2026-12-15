package chat

import "context"

// phaseFor derives the recall phase from server-side round state. The client
// cannot influence it.
func (s *Service) phaseFor(ctx context.Context, userID int64) Phase {
	m := s.recallManager()
	if m == nil {
		return Phase{}
	}
	snap := m.Snapshot(userID)
	if snap.NotebookID == 0 || snap.LastWordID == 0 {
		return Phase{}
	}
	phase := Phase{RecallUnrevealed: !snap.Revealed}
	if nb, err := s.store.NotebookByID(ctx, userID, snap.NotebookID); err == nil {
		phase.NotebookName = nb.Name
		if w, err := s.store.WordByID(ctx, nb.ID, snap.LastWordID); err == nil {
			phase.Word = &RecallWord{NotebookID: nb.ID, WordID: w.ID, Word: w.Word, Translation: w.Translation}
		}
	}
	// If the round exists but the word/notebook disappeared, keep
	// RecallUnrevealed so tools stay closed.
	return phase
}
