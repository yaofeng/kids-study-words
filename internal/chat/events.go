package chat

// Event types pushed over the run's SSE stream and persisted for replay.
const (
	EventTextDelta  = "text_delta"
	EventToolStatus = "tool_status"
	EventProposal   = "proposal"
	EventDone       = "done"
	EventCanceled   = "canceled"
	EventError      = "error"
)

// Event is one persisted chat run event.
type Event struct {
	Seq            int64  `json:"seq"`
	Type           string `json:"type"`
	Time           string `json:"time"`
	Text           string `json:"text,omitempty"`
	Tool           string `json:"tool,omitempty"`
	Label          string `json:"label,omitempty"`
	State          string `json:"state,omitempty"`
	OK             *bool  `json:"ok,omitempty"`
	ProposalID     string `json:"proposal_id,omitempty"`
	Subject        string `json:"subject,omitempty"`
	Change         string `json:"change,omitempty"`
	Impact         int    `json:"impact,omitempty"`
	ProposalStatus string `json:"proposal_status,omitempty"`
	Result         string `json:"result,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
	MessageID      int64  `json:"message_id,omitempty"`
	Code           string `json:"code,omitempty"`
	Message        string `json:"message,omitempty"`
	Retryable      bool   `json:"retryable,omitempty"`
}

// Block is one content block of a persisted chat message.
type Block struct {
	Type       string `json:"type"` // text | tool | proposal | context | error
	Text       string `json:"text,omitempty"`
	Label      string `json:"label,omitempty"`
	OK         *bool  `json:"ok,omitempty"`
	ProposalID string `json:"proposal_id,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Subject    string `json:"subject,omitempty"`
	Change     string `json:"change,omitempty"`
	Impact     int    `json:"impact,omitempty"`
	Status     string `json:"status,omitempty"`
	Result     string `json:"result,omitempty"`
	Kind       string `json:"kind,omitempty"`
	ID         int64  `json:"id,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	Retryable  bool   `json:"retryable,omitempty"`
	RunID      string `json:"run_id,omitempty"`
}
