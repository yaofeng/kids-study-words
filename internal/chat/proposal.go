package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
)

// ProposalResult is the JSON payload returned when a proposal is confirmed or
// canceled.
type ProposalResult struct {
	ProposalID string `json:"proposal_id"`
	Status     string `json:"status"`
	Subject    string `json:"subject"`
	Change     string `json:"change"`
	Impact     int    `json:"impact"`
	Result     string `json:"result"`
}

// Proposal returns one proposal owned by userID.
func (s *Service) Proposal(ctx context.Context, userID int64, proposalID string) (store.ChatProposal, error) {
	return s.store.ChatProposalByID(ctx, userID, proposalID)
}

func proposalSummary(p store.ChatProposal) toolregistry.Preview {
	var out toolregistry.Preview
	if len(p.SummaryJSON) > 0 {
		_ = json.Unmarshal(p.SummaryJSON, &out)
	}
	return out
}

func proposalResult(p store.ChatProposal) ProposalResult {
	summary := proposalSummary(p)
	return ProposalResult{
		ProposalID: p.ID,
		Status:     p.Status,
		Subject:    summary.Subject,
		Change:     summary.Change,
		Impact:     summary.Impact,
		Result:     string(p.ResultJSON),
	}
}

// ConfirmProposal confirms a pending proposal on the initiating device and
// wakes the run waiting for its decision.
func (s *Service) ConfirmProposal(ctx context.Context, userID int64, authSessionHash, proposalID string) (ProposalResult, error) {
	p, err := s.store.ConfirmChatProposal(ctx, userID, proposalID, authSessionHash, s.now())
	if err != nil {
		return ProposalResult{}, err
	}
	s.mu.Lock()
	ar := s.runs[p.RunID]
	s.mu.Unlock()
	if ar == nil {
		// The run is gone; the proposal can no longer execute.
		_ = s.store.InvalidateChatProposals(ctx, userID, p.RunID, s.now())
		return ProposalResult{}, store.ErrChatProposalConflict
	}
	waiter := ar.waiter(p.ID)
	if waiter == nil {
		_ = s.store.InvalidateChatProposals(ctx, userID, p.RunID, s.now())
		return ProposalResult{}, store.ErrChatProposalConflict
	}
	select {
	case waiter <- proposalConfirmed:
	default:
	}
	return proposalResult(p), nil
}

// CancelProposal cancels a pending proposal on the initiating device.
func (s *Service) CancelProposal(ctx context.Context, userID int64, authSessionHash, proposalID string) (ProposalResult, error) {
	p, err := s.store.CancelChatProposal(ctx, userID, proposalID, authSessionHash, s.now())
	if err != nil {
		return ProposalResult{}, err
	}
	s.mu.Lock()
	ar := s.runs[p.RunID]
	s.mu.Unlock()
	if ar != nil {
		if waiter := ar.waiter(p.ID); waiter != nil {
			select {
			case waiter <- proposalCanceled:
			default:
			}
		}
	}
	return proposalResult(p), nil
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (r *activeRun) removeWaiter(proposalID string) {
	r.mu.Lock()
	delete(r.proposalWaiters, proposalID)
	r.mu.Unlock()
}

func (r *activeRun) updateProposalBlock(proposalID, status, result string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.blocks {
		if r.blocks[i].Type == "proposal" && r.blocks[i].ProposalID == proposalID {
			r.blocks[i].Status = status
			if result != "" {
				r.blocks[i].Result = result
			}
			return
		}
	}
}

// applyProposalStatuses syncs proposal block statuses from the database and
// returns proposal status events for blocks that were still waiting.
func (r *activeRun) applyProposalStatuses(proposals []store.ChatProposal) []Event {
	byID := make(map[string]store.ChatProposal, len(proposals))
	for _, p := range proposals {
		byID[p.ID] = p
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var events []Event
	for i := range r.blocks {
		block := &r.blocks[i]
		if block.Type != "proposal" {
			continue
		}
		p, ok := byID[block.ProposalID]
		if !ok {
			continue
		}
		wasWaiting := block.Status == store.ChatProposalStatusPending ||
			block.Status == store.ChatProposalStatusConfirmed ||
			block.Status == store.ChatProposalStatusExecuting ||
			block.Status == ""
		block.Status = p.Status
		if wasWaiting {
			events = append(events, Event{
				Type:           EventProposal,
				ProposalID:     p.ID,
				Tool:           p.ToolName,
				ProposalStatus: p.Status,
				Result:         string(p.ResultJSON),
			})
		}
	}
	return events
}

// RetrySafetyError reports the special message for unknown write results.
func retryUnknownError() error {
	return &userError{
		err: ErrWriteResultUnknown,
		msg: "上一次的操作结果还不确定，暂时不能重试。请刷新确认后再试。",
	}
}

// chainProposals collects proposals from oldRun and its retry ancestors.
func (s *Service) chainProposals(ctx context.Context, userID int64, oldRun store.ChatRun) ([]store.ChatProposal, error) {
	var out []store.ChatProposal
	seen := map[string]bool{oldRun.RunID: true}
	current := oldRun
	for {
		props, err := s.store.ListChatProposalsByRun(ctx, userID, current.RunID)
		if err != nil {
			return nil, err
		}
		out = append(out, props...)
		if current.RetryOfRunID == "" || seen[current.RetryOfRunID] {
			break
		}
		prev, err := s.store.ChatRunByRunID(ctx, userID, current.RetryOfRunID)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			return nil, err
		}
		seen[prev.RunID] = true
		current = prev
	}
	return out, nil
}

// retryResultMap builds the executed-write result map from a retry run's
// ancestor chain. Unknown/executing writes make the retry unsafe.
func (s *Service) retryResultMap(ctx context.Context, userID int64, run store.ChatRun) (map[string]store.ChatProposal, error) {
	if run.RetryOfRunID == "" {
		return nil, nil
	}
	props, err := s.chainProposals(ctx, userID, run)
	if err != nil {
		return nil, err
	}
	out := make(map[string]store.ChatProposal)
	for _, p := range props {
		switch p.Status {
		case store.ChatProposalStatusExecuting, store.ChatProposalStatusUnknown:
			return nil, ErrWriteResultUnknown
		case store.ChatProposalStatusExecuted:
			out[p.ToolName+"\x00"+p.ArgsDigest] = p
		}
	}
	return out, nil
}

// retryResultsFor maps ancestor executed proposals; unlike retryResultMap it
// allows inspecting a failed/canceled old run before creating a new run.
func (s *Service) handleRetryProposals(ctx context.Context, userID int64, oldRun store.ChatRun) error {
	props, err := s.chainProposals(ctx, userID, oldRun)
	if err != nil {
		return err
	}
	invalidated := make(map[string]bool)
	for _, p := range props {
		switch p.Status {
		case store.ChatProposalStatusExecuting, store.ChatProposalStatusUnknown:
			return retryUnknownError()
		case store.ChatProposalStatusPending, store.ChatProposalStatusConfirmed:
			if !invalidated[p.RunID] {
				if err := s.store.InvalidateChatProposals(ctx, userID, p.RunID, s.now()); err != nil {
					return err
				}
				invalidated[p.RunID] = true
			}
		}
	}
	return nil
}

func storedProposalResult(p store.ChatProposal) any {
	if len(p.ResultJSON) == 0 {
		return map[string]any{}
	}
	var out any
	if err := json.Unmarshal(p.ResultJSON, &out); err != nil {
		return map[string]any{}
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

func (s *Service) writeToolSpec(tool toolregistry.Tool, ar *activeRun, retryResults map[string]store.ChatProposal, budget *agentruntime.CallBudget, conversation []agentruntime.Message, effectiveInput string) agentruntime.ToolSpec {
	return agentruntime.ToolSpec{
		Name:        tool.Name,
		Description: tool.Description,
		InputSchema: tool.InputSchema,
		Invoke: func(tctx context.Context, args map[string]any) (any, error) {
			if s.phaseFor(tctx, ar.userID).RecallUnrevealed {
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
				return nil, errRecallToolBlocked
			}
			raw, err := json.Marshal(args)
			if err != nil {
				return nil, fmt.Errorf("参数格式不对")
			}
			if err := s.checkToolTopic(tctx, ar, budget, conversation, effectiveInput, tool.Name, string(raw)); err != nil {
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
				return nil, err
			}
			input, err := tool.Decode(raw)
			if err != nil {
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
				return nil, err
			}
			canonical, err := json.Marshal(input)
			if err != nil {
				return nil, fmt.Errorf("参数格式不对")
			}
			digest := sha256Hex(canonical)

			if ancestor, ok := retryResults[tool.Name+"\x00"+digest]; ok {
				summary := proposalSummary(ancestor)
				result := storedProposalResult(ancestor)
				label := tool.ResultLabel(result)
				ar.emit(tctx, Event{
					Type: EventProposal, ProposalID: ancestor.ID, Tool: tool.Name,
					Subject: summary.Subject, Change: summary.Change, Impact: summary.Impact,
					ProposalStatus: store.ChatProposalStatusExecuted, Result: label,
				})
				ar.addBlock(Block{
					Type: "proposal", ProposalID: ancestor.ID, Tool: tool.Name,
					Subject: summary.Subject, Change: summary.Change, Impact: summary.Impact,
					Status: store.ChatProposalStatusExecuted, Result: label,
				})
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: label, State: "done", OK: boolPtr(true)})
				ar.addToolBlock(tool.Name, label, true)
				return result, nil
			}

			preview, err := tool.Preview(tctx, ar.userID, input)
			if err != nil {
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
				return nil, err
			}
			summaryJSON, err := json.Marshal(preview)
			if err != nil {
				return nil, fmt.Errorf("操作失败，请稍后重试")
			}
			now := s.now()
			proposal, reused, err := s.store.CreateChatProposal(tctx, store.CreateChatProposalParams{
				UserID:          ar.userID,
				SessionID:       ar.sessionID,
				RunID:           ar.runID,
				AuthSessionHash: ar.authSessionHash,
				ToolName:        tool.Name,
				ArgsJSON:        canonical,
				ArgsDigest:      digest,
				SummaryJSON:     summaryJSON,
				ExpiresAt:       now.Add(s.proposalTTL),
				Now:             now,
			})
			if err != nil {
				ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
				return nil, fmt.Errorf("操作失败，请稍后重试")
			}
			if reused {
				switch proposal.Status {
				case store.ChatProposalStatusExecuted:
					result := storedProposalResult(proposal)
					label := tool.ResultLabel(result)
					ar.emit(tctx, Event{
						Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name,
						Subject: preview.Subject, Change: preview.Change, Impact: preview.Impact,
						ProposalStatus: store.ChatProposalStatusExecuted, Result: label,
					})
					ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: label, State: "done", OK: boolPtr(true)})
					ar.addToolBlock(tool.Name, label, true)
					return result, nil
				default:
					return nil, fmt.Errorf("这个操作已经在处理或等待确认中。")
				}
			}

			waiter := ar.registerWaiter(proposal.ID)
			summary := proposalSummary(proposal)
			expiresAt := proposal.ExpiresAt.UTC().Format(time.RFC3339)
			ar.emit(tctx, Event{
				Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name,
				Subject: summary.Subject, Change: summary.Change, Impact: summary.Impact,
				ProposalStatus: store.ChatProposalStatusPending, ExpiresAt: expiresAt,
			})
			ar.addBlock(Block{
				Type: "proposal", ProposalID: proposal.ID, Tool: tool.Name,
				Subject: summary.Subject, Change: summary.Change, Impact: summary.Impact,
				Status: store.ChatProposalStatusPending,
			})
			defer ar.removeWaiter(proposal.ID)

			timer := time.NewTimer(time.Until(proposal.ExpiresAt))
			defer timer.Stop()
			select {
			case decision := <-waiter:
				if decision == proposalCanceled {
					ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusCanceled, "")
					ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, ProposalStatus: store.ChatProposalStatusCanceled})
					return nil, fmt.Errorf("用户取消了操作，操作没有执行。")
				}
				if err := tctx.Err(); err != nil {
					return nil, err
				}
				return s.executeConfirmedProposal(tctx, ar, tool, input, proposal, summary)
			case <-timer.C:
				bgCtx, cancel := context.WithTimeout(context.WithoutCancel(tctx), 5*time.Second)
				_, expireErr := s.store.ExpireChatProposal(bgCtx, ar.userID, proposal.ID, s.now())
				if errors.Is(expireErr, store.ErrChatProposalConflict) {
					current, readErr := s.store.ChatProposalByID(bgCtx, ar.userID, proposal.ID)
					cancel()
					if readErr == nil && current.Status == store.ChatProposalStatusConfirmed {
						return s.executeConfirmedProposal(tctx, ar, tool, input, current, summary)
					}
					ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusInvalidated, "")
					ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, ProposalStatus: store.ChatProposalStatusInvalidated})
					return nil, fmt.Errorf("这个操作已经处理过了。")
				}
				cancel()
				if expireErr != nil {
					return nil, fmt.Errorf("操作失败，请稍后重试")
				}
				ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusExpired, "")
				ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, ProposalStatus: store.ChatProposalStatusExpired})
				return nil, fmt.Errorf("这个操作确认超时了，没有执行。")
			case <-tctx.Done():
				return nil, tctx.Err()
			}
		},
	}
}

func (s *Service) executeConfirmedProposal(
	tctx context.Context,
	ar *activeRun,
	tool toolregistry.Tool,
	input any,
	proposal store.ChatProposal,
	summary toolregistry.Preview,
) (any, error) {
	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(tctx), 5*time.Second)
	_, claimErr := s.store.ClaimChatProposal(bgCtx, ar.userID, proposal.ID, s.now())
	cancel()
	if claimErr != nil {
		ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusInvalidated, "")
		ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, ProposalStatus: store.ChatProposalStatusInvalidated})
		return nil, fmt.Errorf("这个操作已经处理过了。")
	}
	ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "正在处理", State: "running"})
	execCtx, execCancel := context.WithTimeout(context.WithoutCancel(tctx), 30*time.Second)
	out, execErr := tool.Invoke(execCtx, ar.userID, input)
	execCancel()
	if execErr != nil {
		errJSON, _ := json.Marshal(map[string]any{"error": execErr.Error()})
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(tctx), 5*time.Second)
		_ = s.store.FinishChatProposal(finishCtx, ar.userID, proposal.ID, store.ChatProposalStatusFailed, errJSON, s.now())
		cancel()
		ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusFailed, execErr.Error())
		ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, ProposalStatus: store.ChatProposalStatusFailed, Result: execErr.Error()})
		ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: "操作没有成功", State: "failed", OK: boolPtr(false)})
		ar.addToolBlock(tool.Name, "操作没有成功", false)
		return nil, execErr
	}
	resultJSON, err := json.Marshal(out)
	if err != nil {
		resultJSON = []byte(`{}`)
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(tctx), 5*time.Second)
	finishErr := s.store.FinishChatProposal(finishCtx, ar.userID, proposal.ID, store.ChatProposalStatusExecuted, resultJSON, s.now())
	cancel()
	if finishErr != nil {
		ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusUnknown, "")
		ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, ProposalStatus: store.ChatProposalStatusUnknown})
		return nil, fmt.Errorf("操作结果还不确定，请稍后确认。")
	}
	label := tool.ResultLabel(out)
	ar.updateProposalBlock(proposal.ID, store.ChatProposalStatusExecuted, label)
	ar.emit(tctx, Event{Type: EventProposal, ProposalID: proposal.ID, Tool: tool.Name, Subject: summary.Subject, Change: summary.Change, Impact: summary.Impact, ProposalStatus: store.ChatProposalStatusExecuted, Result: label})
	ar.emit(tctx, Event{Type: EventToolStatus, Tool: tool.Name, Label: label, State: "done", OK: boolPtr(true)})
	ar.addToolBlock(tool.Name, label, true)
	return out, nil
}
