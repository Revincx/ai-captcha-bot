package webcaptcha

import "fmt"

// Structured error codes returned when finalizing a pending verification after Turnstile passes.
const (
	ResolveCodeAlreadyApproved       = "already_approved"
	ResolveCodeRequestAlreadyHandled = "request_already_handled"
	ResolveCodeAlreadyRejected       = "already_rejected"
	ResolveCodeUserNotInChat         = "user_not_in_chat"
	ResolveCodeBotPermissionDenied   = "bot_permission_denied"
	ResolveCodeTelegramLimit         = "telegram_limit"
	ResolveCodeFailed                = "resolve_failed"
	ResolveCodeTransient             = "resolve_transient"
)

// ResolveError describes a classified failure (or already-resolved outcome) encountered while
// approving or declining a Telegram join request / post-join restriction after CAPTCHA verification.
type ResolveError struct {
	Code     string
	State    string // e.g. "approved", "rejected", "handled", "resolve_error"
	Terminal bool
	Err      error
}

func (e *ResolveError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return fmt.Sprintf("resolve %s (state=%s terminal=%t): %v", e.Code, e.State, e.Terminal, e.Err)
	}
	return fmt.Sprintf("resolve %s (state=%s terminal=%t)", e.Code, e.State, e.Terminal)
}

func (e *ResolveError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
