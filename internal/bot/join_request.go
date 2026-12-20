package bot

import (
	"context"
	"errors"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func (s *Service) handleChatJoinRequest(ctx *th.Context, req telego.ChatJoinRequest) error {
	chatID := req.Chat.ID
	userID := req.From.ID

	groupCfg, err := s.getGroupConfig(ctx, chatID)
	if err != nil {
		s.logger.Error("load group config failed", "chat_id", chatID, "err", err)
		return nil
	}
	// Strict mutual exclusion: only handle join requests when group mode is join_request.
	if groupCfg.Mode != domain.ModeJoinRequest {
		return nil
	}

	profile := s.collectUserProfile(ctx, chatID, req.From, &req, "join_request", groupCfg.EnableAvatarImage)
	evalRes, evalErr := s.evaluator.Evaluate(ctx, groupCfg, profile, false)
	if evalErr != nil {
		return s.handleJoinRequestError(ctx, groupCfg, req, profile, evalErr)
	}

	switch evalRes.Verdict {
	case domain.VerdictApprove:
		if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			s.logger.Warn("approveChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		_ = s.store.Audit.Insert(ctx, store.AuditEntry{
			ChatID:        chatID,
			UserID:        userID,
			Username:      req.From.Username,
			Mode:          domain.ModeJoinRequest,
			Verdict:       string(domain.VerdictApprove),
			Action:        "approve",
			CompositeRisk: evalRes.CompositeRisk,
			FromCache:     evalRes.FromCache,
			Provider:      evalRes.ProviderName,
			Result:        evalRes,
			CreatedAt:     time.Now().UTC(),
		})
	case domain.VerdictReject:
		if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			s.logger.Warn("declineChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		_ = s.store.Audit.Insert(ctx, store.AuditEntry{
			ChatID:        chatID,
			UserID:        userID,
			Username:      req.From.Username,
			Mode:          domain.ModeJoinRequest,
			Verdict:       string(domain.VerdictReject),
			Action:        "decline",
			CompositeRisk: evalRes.CompositeRisk,
			FromCache:     evalRes.FromCache,
			Provider:      evalRes.ProviderName,
			Result:        evalRes,
			CreatedAt:     time.Now().UTC(),
		})
	case domain.VerdictBorderline:
		s.handleJoinRequestBorderline(ctx, groupCfg, req, profile, evalRes)
	}
	return nil
}

func (s *Service) handleJoinRequestBorderline(ctx context.Context, groupCfg domain.GroupConfig, req telego.ChatJoinRequest, profile domain.UserProfile, evalRes *domain.EvaluationResult) {
	chatID := req.Chat.ID
	userID := req.From.ID
	action := "keep_pending"

	switch groupCfg.BorderlineAction {
	case domain.BorderlineApprove:
		if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			s.logger.Warn("approveChatJoinRequest (borderline) failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		action = "approve"
	case domain.BorderlineReject:
		if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			s.logger.Warn("declineChatJoinRequest (borderline) failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		action = "decline"
	default:
		// Keep pending and invoke pluggable FallbackHandler hook (reserved for future Mini App CAPTCHA).
		if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:  makePendingID(chatID, userID, domain.ModeJoinRequest),
			ChatID:     chatID,
			UserID:     userID,
			UserChatID: req.UserChatID,
			Mode:       domain.ModeJoinRequest,
			Reason:     FallbackReasonBorderline,
			Profile:    profile,
			Evaluation: evalRes,
		}); err != nil {
			s.logger.Warn("record pending join_request failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
	}

	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:        chatID,
		UserID:        userID,
		Username:      req.From.Username,
		Mode:          domain.ModeJoinRequest,
		Verdict:       string(domain.VerdictBorderline),
		Action:        action,
		CompositeRisk: evalRes.CompositeRisk,
		FromCache:     evalRes.FromCache,
		Provider:      evalRes.ProviderName,
		Result:        evalRes,
		CreatedAt:     time.Now().UTC(),
	})
}

func (s *Service) handleJoinRequestError(ctx context.Context, groupCfg domain.GroupConfig, req telego.ChatJoinRequest, profile domain.UserProfile, evalErr error) error {
	chatID := req.Chat.ID
	userID := req.From.ID
	reason := FallbackReasonAPIError
	if errors.Is(evalErr, context.DeadlineExceeded) {
		reason = FallbackReasonTimeout
	}
	s.logger.Warn("AI evaluation failed for join_request", "chat_id", chatID, "user_id", userID, "reason", reason, "err", evalErr)

	action := "keep_pending"
	switch groupCfg.ErrorPolicy {
	case domain.ErrorPolicyFailOpen:
		_ = s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		})
		action = "fail_open_approve"
	case domain.ErrorPolicyFailClosed:
		_ = s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		})
		action = "fail_closed_decline"
	default:
		_ = s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:  makePendingID(chatID, userID, domain.ModeJoinRequest),
			ChatID:     chatID,
			UserID:     userID,
			UserChatID: req.UserChatID,
			Mode:       domain.ModeJoinRequest,
			Reason:     reason,
			Profile:    profile,
			Err:        evalErr,
		})
	}

	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:    chatID,
		UserID:    userID,
		Username:  req.From.Username,
		Mode:      domain.ModeJoinRequest,
		Verdict:   string(reason),
		Action:    action,
		CreatedAt: time.Now().UTC(),
	})
	return nil
}
