package chat

import "errors"

// Sentinel errors returned by the chat service.
var (
	ErrAIDisabled         = errors.New("chat: AI is not configured")
	ErrBusy               = errors.New("chat: session already has an active run")
	ErrInvalidInput       = errors.New("chat: invalid input")
	ErrInvalidContext     = errors.New("chat: invalid context")
	ErrWriteResultUnknown = errors.New("chat: previous write result is unknown")
	ErrAlreadyRetried     = errors.New("chat: run was already retried")
)

// userError wraps a sentinel with a child-readable Chinese message while
// keeping errors.Is working.
type userError struct {
	err error
	msg string
}

func (e *userError) Error() string { return e.msg }
func (e *userError) Unwrap() error { return e.err }

func invalidInput(msg string) error {
	return &userError{err: ErrInvalidInput, msg: msg}
}

func busyError() error {
	return &userError{err: ErrBusy, msg: "正在回复上一条消息，请稍候。"}
}

func alreadyRetriedError() error {
	return &userError{err: ErrAlreadyRetried, msg: "这条回复已经重试过了。"}
}
