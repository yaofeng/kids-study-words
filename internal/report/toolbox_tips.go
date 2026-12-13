package report

import "context"

// MemoryTipToolDescription is the single source of truth for the
// get_memory_tip_candidates tool description shown to the report model.
func MemoryTipToolDescription() string {
	return `读取本次报告当天答错过（至少 1 次）且仍然存在的单词，含音标、中文释义、英文释义和当天答错次数。
写背诵技巧时只能覆盖这里返回的单词，每个单词各写一条；音标和释义是写技巧的依据，不要自己编造读音或词义。`
}

// MemoryTipCandidates returns the words answered wrong at least once during
// the report day. It reads the same cutoff snapshot as the report itself, so
// words added after the cutoff never appear and later answers cannot change a
// candidate's pre-cutoff state.
func (t *Toolbox) MemoryTipCandidates(ctx context.Context) ([]TipCandidate, error) {
	data, err := t.reportData(ctx)
	if err != nil {
		return nil, err
	}
	return TipCandidatesFrom(data), nil
}
