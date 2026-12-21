package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
	"github.com/revincx/ai-captcha-bot/internal/webcaptcha"
)

func (s *Service) handleChatJoinRequest(ctx *th.Context, req telego.ChatJoinRequest) error {
	chatID := req.Chat.ID
	userID := req.From.ID
	isChannel := req.Chat.Type == telego.ChatTypeChannel
	s.cacheChatInfo(chatID, req.Chat.Title, "", req.Chat.Type)

	groupCfg, err := s.getChatConfig(ctx, chatID, req.Chat.Type)
	if err != nil {
		s.logger.ErrorContext(ctx, "load chat config failed", "chat_id", chatID, "chat_type", req.Chat.Type, "err", err)
		return nil
	}
	// Strict mutual exclusion: only handle join requests when chat mode is join_request.
	if groupCfg.Mode != domain.ModeJoinRequest {
		s.logger.DebugContext(ctx, "ignoring chat_join_request: mode mismatch",
			"chat_id", chatID,
			"chat_type", req.Chat.Type,
			"user_id", userID,
			"group_mode", string(groupCfg.Mode),
		)
		return nil
	}

	s.logger.InfoContext(ctx, "received chat_join_request",
		"chat_id", chatID,
		"chat_title", req.Chat.Title,
		"chat_type", req.Chat.Type,
		"user_id", userID,
		"username", req.From.Username,
		"display_name", req.From.FirstName,
		"user_chat_id", req.UserChatID,
		"has_query_id", req.QueryID != "",
		"has_bio", req.Bio != "",
		"has_invite_link", req.InviteLink != nil,
	)

	// Telegram Guard Bot mode applies only to groups (channels have no Guard Mode popup).
	if !isChannel && s.cfg != nil && s.cfg.WebCaptcha.Enabled && s.cfg.WebCaptcha.GuardBotMode && req.QueryID != "" {
		return s.handleGuardBotJoinRequest(ctx, groupCfg, req)
	}

	// When AI evaluation is disabled (globally or via per-group ForceCaptcha), route directly to Web Captcha.
	if !s.shouldUseAI(groupCfg) {
		return s.handleJoinRequestDirectCaptcha(ctx, groupCfg, req)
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
			s.logger.WarnContext(ctx, "approveChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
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
		s.logger.InfoContext(ctx, "join_request processed",
			"chat_id", chatID,
			"user_id", userID,
			"username", req.From.Username,
			"verdict", string(domain.VerdictApprove),
			"action", "approve",
			"composite_risk", evalRes.CompositeRisk,
			"from_cache", evalRes.FromCache,
			"provider", evalRes.ProviderName,
			"reasons", evalRes.Reasons,
		)
	case domain.VerdictReject:
		declineErr := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		})
		if declineErr != nil {
			s.logger.WarnContext(ctx, "declineChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", declineErr)
		} else if isChannel {
			s.sendChannelJoinRejectedDM(ctx, groupCfg, req)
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
		s.logger.InfoContext(ctx, "join_request processed",
			"chat_id", chatID,
			"user_id", userID,
			"username", req.From.Username,
			"verdict", string(domain.VerdictReject),
			"action", "decline",
			"composite_risk", evalRes.CompositeRisk,
			"from_cache", evalRes.FromCache,
			"provider", evalRes.ProviderName,
			"reasons", evalRes.Reasons,
		)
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
		declineErr := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		})
		if declineErr != nil {
			s.logger.Warn("declineChatJoinRequest (borderline) failed", "chat_id", chatID, "user_id", userID, "err", declineErr)
		} else if groupCfg.IsChannel() {
			s.sendChannelJoinRejectedDM(ctx, groupCfg, req)
		}
		action = "decline"
	default:
		// Keep pending and invoke pluggable FallbackHandler hook (e.g. Mini App CAPTCHA).
		if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:   makePendingID(chatID, userID, domain.ModeJoinRequest),
			ChatID:      chatID,
			UserID:      userID,
			UserChatID:  req.UserChatID,
			Mode:        domain.ModeJoinRequest,
			Reason:      FallbackReasonBorderline,
			GroupConfig: groupCfg,
			Profile:     profile,
			Evaluation:  evalRes,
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
	s.logger.InfoContext(ctx, "join_request processed",
		"chat_id", chatID,
		"user_id", userID,
		"username", req.From.Username,
		"verdict", string(domain.VerdictBorderline),
		"action", action,
		"composite_risk", evalRes.CompositeRisk,
		"from_cache", evalRes.FromCache,
		"provider", evalRes.ProviderName,
		"reasons", evalRes.Reasons,
	)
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
		declineErr := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		})
		if declineErr != nil {
			s.logger.WarnContext(ctx, "declineChatJoinRequest (fail_closed) failed", "chat_id", chatID, "user_id", userID, "err", declineErr)
		} else if groupCfg.IsChannel() {
			s.sendChannelJoinRejectedDM(ctx, groupCfg, req)
		}
		action = "fail_closed_decline"
	default:
		_ = s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:   makePendingID(chatID, userID, domain.ModeJoinRequest),
			ChatID:      chatID,
			UserID:      userID,
			UserChatID:  req.UserChatID,
			Mode:        domain.ModeJoinRequest,
			Reason:      reason,
			GroupConfig: groupCfg,
			Profile:     profile,
			Err:         evalErr,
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
	s.logger.InfoContext(ctx, "join_request processed",
		"chat_id", chatID,
		"user_id", userID,
		"username", req.From.Username,
		"verdict", string(reason),
		"action", action,
	)
	return nil
}

func (s *Service) sendChannelJoinRejectedDM(ctx context.Context, groupCfg domain.GroupConfig, req telego.ChatJoinRequest) {
	if s.bot == nil || req.UserChatID == 0 {
		return
	}
	loc := s.resolveLocale(groupCfg, &req.From)
	title := req.Chat.Title
	if title == "" {
		title = s.GetGroupTitle(ctx, req.Chat.ID)
	}
	if title == "" {
		title = fmt.Sprintf("%d", req.Chat.ID)
	}
	text := i18n.T(loc, i18n.KeyFallbackDMRejectedChannel, html.EscapeString(title))
	if _, err := s.bot.SendMessage(ctx, tu.Message(tu.ID(req.UserChatID), text).WithParseMode(telego.ModeHTML)); err != nil {
		s.logger.DebugContext(ctx, "send channel rejection DM failed",
			"chat_id", req.Chat.ID,
			"user_id", req.From.ID,
			"user_chat_id", req.UserChatID,
			"err", err,
		)
	}
}

func (s *Service) handleJoinRequestDirectCaptcha(ctx context.Context, groupCfg domain.GroupConfig, req telego.ChatJoinRequest) error {
	chatID := req.Chat.ID
	userID := req.From.ID
	profile := domain.UserProfile{
		UserID:       req.From.ID,
		FirstName:    req.From.FirstName,
		LastName:     req.From.LastName,
		Username:     req.From.Username,
		LanguageCode: req.From.LanguageCode,
		ChatID:       chatID,
		ChatTitle:    req.Chat.Title,
		JoinSource:   "join_request",
		ObservedAt:   time.Now().UTC(),
	}
	if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
		PendingID:   makePendingID(chatID, userID, domain.ModeJoinRequest),
		ChatID:      chatID,
		UserID:      userID,
		UserChatID:  req.UserChatID,
		Mode:        domain.ModeJoinRequest,
		Reason:      FallbackReasonDirectCaptcha,
		GroupConfig: groupCfg,
		Profile:     profile,
	}); err != nil {
		s.logger.WarnContext(ctx, "direct web captcha fallback for join_request failed", "chat_id", chatID, "user_id", userID, "err", err)
	}
	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:    chatID,
		UserID:    userID,
		Username:  req.From.Username,
		Mode:      domain.ModeJoinRequest,
		Verdict:   string(FallbackReasonDirectCaptcha),
		Action:    "web_captcha",
		CreatedAt: time.Now().UTC(),
	})
	s.logger.InfoContext(ctx, "join_request routed directly to web captcha",
		"chat_id", chatID,
		"user_id", userID,
		"username", req.From.Username,
	)
	return nil
}

func (s *Service) handleGuardBotJoinRequest(ctx context.Context, groupCfg domain.GroupConfig, req telego.ChatJoinRequest) error {
	chatID := req.Chat.ID
	userID := req.From.ID
	pendingID := makePendingID(chatID, userID, domain.ModeJoinRequest)
	aiEnabled := s.shouldUseAI(groupCfg)

	rawToken, externalRef, err := webcaptcha.GenerateToken()
	if err != nil {
		s.logger.ErrorContext(ctx, "guard bot generate token failed", "chat_id", chatID, "user_id", userID, "err", err)
		return nil
	}

	initialStatus := store.PendingStatusEvaluating
	initialReason := "evaluating"
	if !aiEnabled {
		initialStatus = store.PendingStatusActive
		initialReason = string(FallbackReasonDirectCaptcha)
	}

	expiresAt := time.Now().UTC().Add(s.effectiveChallengeTTL(groupCfg))
	if err := s.store.Pending.Upsert(ctx, store.PendingVerification{
		ID:          pendingID,
		ChatID:      chatID,
		UserID:      userID,
		UserChatID:  req.UserChatID,
		QueryID:     req.QueryID,
		Mode:        domain.ModeJoinRequest,
		Reason:      initialReason,
		Status:      initialStatus,
		ExternalRef: externalRef,
		ExpiresAt:   expiresAt,
	}); err != nil {
		s.logger.ErrorContext(ctx, "guard bot upsert pending failed", "chat_id", chatID, "user_id", userID, "err", err)
		return nil
	}

	// Must invoke sendChatJoinRequestWebApp quickly (Telegram deadline is 10 seconds).
	verifyURL := webcaptcha.BuildVerifyURL(s.cfg.WebCaptcha.PublicURL, rawToken)
	if err := s.bot.SendChatJoinRequestWebApp(ctx, &telego.SendChatJoinRequestWebAppParams{
		ChatJoinRequestQueryID: req.QueryID,
		WebAppURL:              verifyURL,
	}); err != nil {
		s.logger.WarnContext(ctx, "sendChatJoinRequestWebApp failed",
			"chat_id", chatID,
			"user_id", userID,
			"external_ref", externalRef,
			"ai_enabled", aiEnabled,
			"err", err,
		)
	} else {
		s.logger.InfoContext(ctx, "guard bot miniapp launched",
			"chat_id", chatID,
			"user_id", userID,
			"external_ref", externalRef,
			"ai_enabled", aiEnabled,
		)
	}

	if !aiEnabled {
		_ = s.store.Audit.Insert(ctx, store.AuditEntry{
			ChatID:    chatID,
			UserID:    userID,
			Username:  req.From.Username,
			Mode:      domain.ModeJoinRequest,
			Verdict:   string(FallbackReasonDirectCaptcha),
			Action:    "guard_web_captcha",
			CreatedAt: time.Now().UTC(),
		})
		return nil
	}

	profile := s.collectUserProfile(ctx, chatID, req.From, &req, "join_request", groupCfg.EnableAvatarImage)
	evalRes, evalErr := s.evaluator.Evaluate(ctx, groupCfg, profile, false)

	var (
		verdict     string
		action      string
		targetStat  string
		needsWebCap bool
		reason      FallbackReason
		riskScore   float64
		fromCache   bool
		provName    string
	)

	if evalErr != nil {
		reason = FallbackReasonAPIError
		if errors.Is(evalErr, context.DeadlineExceeded) {
			reason = FallbackReasonTimeout
		}
		verdict = string(reason)
		s.logger.WarnContext(ctx, "AI evaluation failed for guard bot join_request",
			"chat_id", chatID,
			"user_id", userID,
			"reason", reason,
			"err", evalErr,
		)
		switch groupCfg.ErrorPolicy {
		case domain.ErrorPolicyFailOpen:
			targetStat = store.PendingStatusApproved
			action = "guard_fail_open_approve"
		case domain.ErrorPolicyFailClosed:
			targetStat = store.PendingStatusRejected
			action = "guard_fail_closed_decline"
		default:
			needsWebCap = true
			action = "guard_web_captcha"
		}
	} else {
		verdict = string(evalRes.Verdict)
		riskScore = evalRes.CompositeRisk
		fromCache = evalRes.FromCache
		provName = evalRes.ProviderName
		switch evalRes.Verdict {
		case domain.VerdictApprove:
			targetStat = store.PendingStatusApproved
			action = "guard_approve"
		case domain.VerdictReject:
			targetStat = store.PendingStatusRejected
			action = "guard_decline"
		case domain.VerdictBorderline:
			reason = FallbackReasonBorderline
			switch groupCfg.BorderlineAction {
			case domain.BorderlineApprove:
				targetStat = store.PendingStatusApproved
				action = "guard_approve"
			case domain.BorderlineReject:
				targetStat = store.PendingStatusRejected
				action = "guard_decline"
			default:
				needsWebCap = true
				action = "guard_web_captcha"
			}
		}
	}

	mu := s.lockPending(pendingID)
	mu.Lock()
	defer mu.Unlock()

	if needsWebCap {
		challengeExp := time.Now().UTC().Add(s.effectiveChallengeTTL(groupCfg))
		if err := s.store.Pending.Upsert(ctx, store.PendingVerification{
			ID:          pendingID,
			ChatID:      chatID,
			UserID:      userID,
			UserChatID:  req.UserChatID,
			QueryID:     req.QueryID,
			Mode:        domain.ModeJoinRequest,
			Reason:      string(reason),
			Status:      store.PendingStatusActive,
			ExternalRef: externalRef,
			Result:      evalRes,
			ExpiresAt:   challengeExp,
		}); err != nil {
			s.logger.ErrorContext(ctx, "guard bot activate captcha challenge failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
	} else {
		answer := "decline"
		if targetStat == store.PendingStatusApproved {
			answer = "approve"
		}
		if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
			ChatJoinRequestQueryID: req.QueryID,
			Result:                 answer,
		}); err != nil {
			s.logger.WarnContext(ctx, "answerChatJoinRequestQuery failed",
				"chat_id", chatID,
				"user_id", userID,
				"result", answer,
				"err", err,
			)
			_, upperDesc, _ := telegramErrInfo(err)
			switch {
			case strings.Contains(upperDesc, "USER_ALREADY_PARTICIPANT"):
				targetStat = store.PendingStatusApproved
			case strings.Contains(upperDesc, "HIDE_REQUESTER_MISSING"), strings.Contains(upperDesc, "QUERY_ID_INVALID"):
				if member, ok := s.getChatMemberBestEffort(ctx, chatID, userID); ok {
					if isActiveChatMember(member) {
						targetStat = store.PendingStatusApproved
					} else if member.MemberStatus() == telego.MemberStatusBanned {
						targetStat = store.PendingStatusRejected
					} else {
						targetStat = store.PendingStatusClosed
					}
				} else {
					targetStat = store.PendingStatusClosed
				}
			}
		}
		_, _ = s.store.Pending.TransitionStatus(ctx, pendingID, store.PendingStatusEvaluating, targetStat, externalRef)
	}

	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:        chatID,
		UserID:        userID,
		Username:      req.From.Username,
		Mode:          domain.ModeJoinRequest,
		Verdict:       verdict,
		Action:        action,
		CompositeRisk: riskScore,
		FromCache:     fromCache,
		Provider:      provName,
		Result:        evalRes,
		CreatedAt:     time.Now().UTC(),
	})
	s.logger.InfoContext(ctx, "guard bot join_request processed",
		"chat_id", chatID,
		"user_id", userID,
		"verdict", verdict,
		"action", action,
		"external_ref", externalRef,
		"needs_web_captcha", needsWebCap,
		"composite_risk", riskScore,
		"from_cache", fromCache,
	)
	return nil
}
