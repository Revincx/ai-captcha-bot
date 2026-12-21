package bot

import (
	"context"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

// FallbackReason identifies why a user/request was routed to the fallback hook.
type FallbackReason string

const (
	FallbackReasonBorderline    FallbackReason = "borderline"
	FallbackReasonAPIError      FallbackReason = "api_error"
	FallbackReasonTimeout       FallbackReason = "timeout"
	FallbackReasonDirectCaptcha FallbackReason = "direct_captcha"
)

// FallbackRequest carries all information needed by a fallback verification flow
// (such as the Telegram Mini App Cloudflare Turnstile Web Captcha handler).
type FallbackRequest struct {
	PendingID        string
	ChatID           int64
	UserID           int64
	UserChatID       int64
	Mode             domain.VerificationMode
	Reason           FallbackReason
	GroupConfig      domain.GroupConfig
	Profile          domain.UserProfile
	Evaluation       *domain.EvaluationResult
	Err              error
	PromptMessageID  int // Existing group prompt message ID to edit in-place (post_join), if any.
	ServiceMessageID int // Join service message ID to reply to or delete on rejection (post_join), if any.
}

// FallbackOutcome describes the action taken by a FallbackHandler.
type FallbackOutcome struct {
	Handled     bool
	MessageID   int
	ExternalRef string
	ExpiresAt   time.Time
}

// FallbackHandler is the pluggable hook invoked for uncertain (borderline), AI error,
// or AI timeout cases when the group's policy resolves to "pending".
type FallbackHandler interface {
	Handle(ctx context.Context, req FallbackRequest) (FallbackOutcome, error)
}

// KeepPendingFallbackHandler is the fallback implementation used when web_captcha is disabled:
// it takes no extra Telegram action so join requests remain pending and post_join users
// remain muted/restricted while a pending_verifications record is kept in SQLite.
type KeepPendingFallbackHandler struct{}

func NewKeepPendingFallbackHandler() *KeepPendingFallbackHandler {
	return &KeepPendingFallbackHandler{}
}

func (h *KeepPendingFallbackHandler) Handle(_ context.Context, _ FallbackRequest) (FallbackOutcome, error) {
	return FallbackOutcome{Handled: false}, nil
}
