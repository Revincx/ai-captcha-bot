package bot

import (
	"context"
	"errors"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
	"github.com/revincx/ai-captcha-bot/internal/webcaptcha"
)

func baseUserProfile(chatID int64, chatTitle string, user telego.User, joinReq *telego.ChatJoinRequest, joinSource string) domain.UserProfile {
	profile := domain.UserProfile{
		UserID:       user.ID,
		FirstName:    user.FirstName,
		LastName:     user.LastName,
		Username:     user.Username,
		LanguageCode: user.LanguageCode,
		IsPremium:    user.IsPremium,
		ChatID:       chatID,
		ChatTitle:    chatTitle,
		JoinSource:   joinSource,
		ObservedAt:   time.Now().UTC(),
	}
	if joinReq != nil && joinReq.Bio != "" {
		profile.Bio = joinReq.Bio
	}
	return profile
}

func (s *Service) shouldBanOnJoinRequestReject(groupCfg domain.GroupConfig) bool {
	return !groupCfg.IsChannel() && groupCfg.FailAction == domain.FailActionBan
}

func (s *Service) banJoinRequestUser(ctx context.Context, chatID, userID int64, reason string) bool {
	if s.bot == nil {
		return false
	}
	if err := s.bot.BanChatMember(ctx, &telego.BanChatMemberParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: userID,
	}); err != nil {
		s.logger.WarnContext(ctx, "banChatMember (join_request) failed",
			"chat_id", chatID,
			"user_id", userID,
			"reason", reason,
			"err", err,
		)
		return true
	}
	return false
}

func (s *Service) declineJoinRequestFast(ctx context.Context, chatID, userID int64, queryID string) {
	if s.bot == nil {
		return
	}
	if queryID != "" {
		if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
			ChatJoinRequestQueryID: queryID,
			Result:                 "decline",
		}); err != nil {
			s.logger.WarnContext(ctx, "fast answerChatJoinRequestQuery(decline) failed", "chat_id", chatID, "user_id", userID, "err", err)
			if isQueryIDInvalidError(err) {
				if fbErr := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
					ChatID: telego.ChatID{ID: chatID},
					UserID: userID,
				}); fbErr != nil {
					s.logger.WarnContext(ctx, "fast declineChatJoinRequest fallback failed", "chat_id", chatID, "user_id", userID, "err", fbErr)
				}
			}
		}
		return
	}
	if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: userID,
	}); err != nil {
		s.logger.WarnContext(ctx, "fast declineChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
	}
}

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
	isGuard := !isChannel && s.cfg != nil && s.cfg.WebCaptcha.Enabled && s.cfg.WebCaptcha.GuardBotMode && req.QueryID != ""
	guardQueryID := ""
	if isGuard {
		guardQueryID = req.QueryID
	}

	rlEnabled := s.isRateLimitEnabled(groupCfg)
	release, acquired := s.joinGate.TryAcquire(chatUserKey{chatID: chatID, userID: userID})
	if !acquired {
		if rlEnabled && !s.isOwner(userID) {
			decision := s.rateLimiter.CheckAndRecordAttempt(chatID, userID)
			if decision.Action == rateLimitTempBanNow {
				s.tempBanRateLimitedUser(ctx, groupCfg, chatID, userID, req.From.Username, userDisplayName(req.From), req.Chat.Type, guardQueryID, domain.ModeJoinRequest, 0, decision)
				return nil
			}
			if guardQueryID != "" && (decision.Action == rateLimitAlreadyBanned || decision.Action == rateLimitCooldown) {
				s.declineJoinRequestFast(ctx, chatID, userID, guardQueryID)
			}
		}
		s.logger.DebugContext(ctx, "dropping duplicate in-flight chat_join_request", "chat_id", chatID, "user_id", userID)
		return nil
	}
	defer release()

	if rlEnabled && !s.isOwner(userID) {
		decision := s.rateLimiter.CheckAndRecordAttempt(chatID, userID)
		switch decision.Action {
		case rateLimitTempBanNow:
			s.tempBanRateLimitedUser(ctx, groupCfg, chatID, userID, req.From.Username, userDisplayName(req.From), req.Chat.Type, guardQueryID, domain.ModeJoinRequest, 0, decision)
			return nil
		case rateLimitAlreadyBanned, rateLimitCooldown:
			s.declineJoinRequestFast(ctx, chatID, userID, guardQueryID)
			s.logger.InfoContext(ctx, "join_request rate limited",
				"chat_id", chatID,
				"user_id", userID,
				"reason", decision.Reason,
				"attempts", decision.Attempts,
				"until", decision.Until.Format(time.RFC3339),
			)
			return nil
		}
	}

	if isGuard {
		return s.handleGuardBotJoinRequest(ctx, groupCfg, req)
	}

	// When AI evaluation is disabled (globally or via per-group ForceCaptcha), route directly to Web Captcha.
	if !s.shouldUseAI(groupCfg) {
		return s.handleJoinRequestDirectCaptcha(ctx, groupCfg, req)
	}

	profile := baseUserProfile(chatID, req.Chat.Title, req.From, &req, "join_request")
	var (
		evalRes *domain.EvaluationResult
		evalErr error
		cached  bool
	)
	if s.evaluator != nil {
		evalRes, cached = s.evaluator.LookupCached(ctx, groupCfg, profile)
	}
	if !cached {
		if rlEnabled && !s.isOwner(userID) && !s.rateLimiter.AllowAIEvaluation(chatID, userID) {
			s.logger.WarnContext(ctx, "ai evaluation rate limit exceeded for join_request",
				"chat_id", chatID,
				"user_id", userID,
				"web_captcha_enabled", s.isWebCaptchaEnabled(),
			)
			if s.isWebCaptchaEnabled() {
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
					s.logger.WarnContext(ctx, "ai-cap web captcha fallback for join_request failed", "chat_id", chatID, "user_id", userID, "err", err)
				}
				s.recordAudit(ctx, groupCfg, store.AuditEntry{
					EventType: store.AuditEventRateLimit,
					ChatID:    chatID,
					UserID:    userID,
					Username:  req.From.Username,
					Mode:      domain.ModeJoinRequest,
					Verdict:   "rate_limited",
					Action:    "ai_cap_web_captcha",
					CreatedAt: time.Now().UTC(),
				}, auditEventMeta{
					ChatTitle:       req.Chat.Title,
					UserDisplayName: userDisplayName(req.From),
				})
				return nil
			}
			s.rateLimiter.RecordRejection(chatID, userID)
			actionFailed := false
			if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
				ChatID: telego.ChatID{ID: chatID},
				UserID: userID,
			}); err != nil {
				actionFailed = true
				s.logger.WarnContext(ctx, "ai-cap declineChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
			}
			s.recordAudit(ctx, groupCfg, store.AuditEntry{
				EventType: store.AuditEventRateLimit,
				ChatID:    chatID,
				UserID:    userID,
				Username:  req.From.Username,
				Mode:      domain.ModeJoinRequest,
				Verdict:   "rate_limited",
				Action:    "ai_cap_decline",
				CreatedAt: time.Now().UTC(),
			}, auditEventMeta{
				ChatTitle:       req.Chat.Title,
				UserDisplayName: userDisplayName(req.From),
				ActionFailed:    actionFailed,
			})
			return nil
		}
		profile = s.collectUserProfile(ctx, chatID, req.From, &req, "join_request", groupCfg.EnableAvatarImage)
		evalRes, evalErr = s.evaluator.Evaluate(ctx, groupCfg, profile, false)
	}
	if evalErr != nil {
		return s.handleJoinRequestError(ctx, groupCfg, req, profile, evalErr)
	}

	switch evalRes.Verdict {
	case domain.VerdictApprove:
		actionFailed := false
		if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			actionFailed = true
			s.logger.WarnContext(ctx, "approveChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType:     store.AuditEventVerification,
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
		}, auditEventMeta{
			ChatTitle:       req.Chat.Title,
			UserDisplayName: userDisplayName(req.From),
			ActionFailed:    actionFailed,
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
		if rlEnabled {
			s.rateLimiter.RecordRejection(chatID, userID)
		}
		action := "decline"
		actionFailed := false
		if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			actionFailed = true
			s.logger.WarnContext(ctx, "declineChatJoinRequest failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		if s.shouldBanOnJoinRequestReject(groupCfg) {
			action = "decline_ban"
			if s.banJoinRequestUser(ctx, chatID, userID, "reject") {
				actionFailed = true
			}
		}
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType:     store.AuditEventVerification,
			ChatID:        chatID,
			UserID:        userID,
			Username:      req.From.Username,
			Mode:          domain.ModeJoinRequest,
			Verdict:       string(domain.VerdictReject),
			Action:        action,
			CompositeRisk: evalRes.CompositeRisk,
			FromCache:     evalRes.FromCache,
			Provider:      evalRes.ProviderName,
			Result:        evalRes,
			CreatedAt:     time.Now().UTC(),
		}, auditEventMeta{
			ChatTitle:       req.Chat.Title,
			UserDisplayName: userDisplayName(req.From),
			ActionFailed:    actionFailed,
		})
		s.logger.InfoContext(ctx, "join_request processed",
			"chat_id", chatID,
			"user_id", userID,
			"username", req.From.Username,
			"verdict", string(domain.VerdictReject),
			"action", action,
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
	actionFailed := false

	switch groupCfg.BorderlineAction {
	case domain.BorderlineApprove:
		if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			actionFailed = true
			s.logger.Warn("approveChatJoinRequest (borderline) failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		action = "approve"
	case domain.BorderlineReject:
		if s.isRateLimitEnabled(groupCfg) {
			s.rateLimiter.RecordRejection(chatID, userID)
		}
		if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			actionFailed = true
			s.logger.Warn("declineChatJoinRequest (borderline) failed", "chat_id", chatID, "user_id", userID, "err", err)
		}
		action = "decline"
		if s.shouldBanOnJoinRequestReject(groupCfg) {
			action = "decline_ban"
			if s.banJoinRequestUser(ctx, chatID, userID, "borderline_reject") {
				actionFailed = true
			}
		}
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

	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType:     store.AuditEventVerification,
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
	}, auditEventMeta{
		ChatTitle:       req.Chat.Title,
		UserDisplayName: userDisplayName(req.From),
		ActionFailed:    actionFailed,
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
	actionFailed := false
	switch groupCfg.ErrorPolicy {
	case domain.ErrorPolicyFailOpen:
		if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			actionFailed = true
		}
		action = "fail_open_approve"
	case domain.ErrorPolicyFailClosed:
		if s.isRateLimitEnabled(groupCfg) {
			s.rateLimiter.RecordRejection(chatID, userID)
		}
		if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			actionFailed = true
			s.logger.WarnContext(ctx, "declineChatJoinRequest (fail_closed) failed", "chat_id", chatID, "user_id", userID, "err", err)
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

	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType: store.AuditEventVerification,
		ChatID:    chatID,
		UserID:    userID,
		Username:  req.From.Username,
		Mode:      domain.ModeJoinRequest,
		Verdict:   string(reason),
		Action:    action,
		CreatedAt: time.Now().UTC(),
	}, auditEventMeta{
		ChatTitle:       req.Chat.Title,
		UserDisplayName: userDisplayName(req.From),
		ActionFailed:    actionFailed,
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
	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType: store.AuditEventVerification,
		ChatID:    chatID,
		UserID:    userID,
		Username:  req.From.Username,
		Mode:      domain.ModeJoinRequest,
		Verdict:   string(FallbackReasonDirectCaptcha),
		Action:    "web_captcha",
		CreatedAt: time.Now().UTC(),
	}, auditEventMeta{
		ChatTitle:       req.Chat.Title,
		UserDisplayName: userDisplayName(req.From),
		SkipPush:        true,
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

	if !aiEnabled {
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
		action, _ := s.launchGuardWebCaptcha(ctx, groupCfg, req, profile, pendingID, FallbackReasonDirectCaptcha, nil, false)
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType: store.AuditEventVerification,
			ChatID:    chatID,
			UserID:    userID,
			Username:  req.From.Username,
			Mode:      domain.ModeJoinRequest,
			Verdict:   string(FallbackReasonDirectCaptcha),
			Action:    action,
			CreatedAt: time.Now().UTC(),
		}, auditEventMeta{
			ChatTitle:       req.Chat.Title,
			UserDisplayName: userDisplayName(req.From),
			SkipPush:        true,
		})
		return nil
	}

	rlEnabled := s.isRateLimitEnabled(groupCfg)
	profile := baseUserProfile(chatID, req.Chat.Title, req.From, &req, "join_request")
	var (
		evalRes *domain.EvaluationResult
		evalErr error
		cached  bool
	)
	if s.evaluator != nil {
		evalRes, cached = s.evaluator.LookupCached(ctx, groupCfg, profile)
	}
	if !cached {
		if rlEnabled && !s.isOwner(userID) && !s.rateLimiter.AllowAIEvaluation(chatID, userID) {
			s.logger.WarnContext(ctx, "ai evaluation rate limit exceeded for guard bot join_request",
				"chat_id", chatID,
				"user_id", userID,
				"web_captcha_enabled", s.isWebCaptchaEnabled(),
			)
			if s.isWebCaptchaEnabled() {
				action, _ := s.launchGuardWebCaptcha(ctx, groupCfg, req, profile, pendingID, FallbackReasonDirectCaptcha, nil, true)
				auditAction := "guard_ai_cap_web_captcha"
				if action == "guard_fallback_dm_captcha" {
					auditAction = "ai_cap_web_captcha"
				}
				s.recordAudit(ctx, groupCfg, store.AuditEntry{
					EventType: store.AuditEventRateLimit,
					ChatID:    chatID,
					UserID:    userID,
					Username:  req.From.Username,
					Mode:      domain.ModeJoinRequest,
					Verdict:   "rate_limited",
					Action:    auditAction,
					CreatedAt: time.Now().UTC(),
				}, auditEventMeta{
					ChatTitle:       req.Chat.Title,
					UserDisplayName: userDisplayName(req.From),
				})
				return nil
			}
			s.rateLimiter.RecordRejection(chatID, userID)
			s.declineJoinRequestFast(ctx, chatID, userID, req.QueryID)
			s.recordAudit(ctx, groupCfg, store.AuditEntry{
				EventType: store.AuditEventRateLimit,
				ChatID:    chatID,
				UserID:    userID,
				Username:  req.From.Username,
				Mode:      domain.ModeJoinRequest,
				Verdict:   "rate_limited",
				Action:    "ai_cap_decline",
				CreatedAt: time.Now().UTC(),
			}, auditEventMeta{
				ChatTitle:       req.Chat.Title,
				UserDisplayName: userDisplayName(req.From),
			})
			return nil
		}
		profile = s.collectUserProfile(ctx, chatID, req.From, &req, "join_request", groupCfg.EnableAvatarImage)
		evalRes, evalErr = s.evaluator.Evaluate(ctx, groupCfg, profile, false)
	}

	var (
		verdict     string
		action      string
		approve     bool
		banUser     bool
		needsWebCap bool
		reason      FallbackReason
		riskScore   float64
		fromCache   bool
		provName    string
		externalRef string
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
			approve = true
			action = "guard_fail_open_approve"
		case domain.ErrorPolicyFailClosed:
			if rlEnabled {
				s.rateLimiter.RecordRejection(chatID, userID)
			}
			approve = false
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
			approve = true
			action = "guard_approve"
		case domain.VerdictReject:
			if rlEnabled {
				s.rateLimiter.RecordRejection(chatID, userID)
			}
			approve = false
			action = "guard_decline"
			if s.shouldBanOnJoinRequestReject(groupCfg) {
				banUser = true
				action = "guard_decline_ban"
			}
		case domain.VerdictBorderline:
			reason = FallbackReasonBorderline
			switch groupCfg.BorderlineAction {
			case domain.BorderlineApprove:
				approve = true
				action = "guard_approve"
			case domain.BorderlineReject:
				if rlEnabled {
					s.rateLimiter.RecordRejection(chatID, userID)
				}
				approve = false
				action = "guard_decline"
				if s.shouldBanOnJoinRequestReject(groupCfg) {
					banUser = true
					action = "guard_decline_ban"
				}
			default:
				needsWebCap = true
				action = "guard_web_captcha"
			}
		}
	}

	actionFailed := false
	if needsWebCap {
		action, externalRef = s.launchGuardWebCaptcha(ctx, groupCfg, req, profile, pendingID, reason, evalRes, true)
	} else {
		answer := "decline"
		if approve {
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
			if isQueryIDInvalidError(err) {
				if approve {
					if fbErr := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
						ChatID: telego.ChatID{ID: chatID},
						UserID: userID,
					}); fbErr != nil {
						actionFailed = true
						s.logger.WarnContext(ctx, "approveChatJoinRequest fallback after guard query invalid failed",
							"chat_id", chatID,
							"user_id", userID,
							"err", fbErr,
						)
					}
				} else {
					if fbErr := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
						ChatID: telego.ChatID{ID: chatID},
						UserID: userID,
					}); fbErr != nil {
						actionFailed = true
						s.logger.WarnContext(ctx, "declineChatJoinRequest fallback after guard query invalid failed",
							"chat_id", chatID,
							"user_id", userID,
							"err", fbErr,
						)
					}
				}
			} else {
				actionFailed = true
			}
		}
		if banUser {
			if s.banJoinRequestUser(ctx, chatID, userID, action) {
				actionFailed = true
			}
		}
	}

	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType:     store.AuditEventVerification,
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
	}, auditEventMeta{
		ChatTitle:       req.Chat.Title,
		UserDisplayName: userDisplayName(req.From),
		ActionFailed:    actionFailed,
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

func (s *Service) launchGuardWebCaptcha(
	ctx context.Context,
	groupCfg domain.GroupConfig,
	req telego.ChatJoinRequest,
	profile domain.UserProfile,
	pendingID string,
	reason FallbackReason,
	evalRes *domain.EvaluationResult,
	aiEnabled bool,
) (string, string) {
	chatID := req.Chat.ID
	userID := req.From.ID

	rawToken, externalRef, err := webcaptcha.GenerateToken()
	if err != nil {
		s.logger.ErrorContext(ctx, "guard bot generate token failed", "chat_id", chatID, "user_id", userID, "err", err)
		return "guard_web_captcha", ""
	}

	unlock := s.lockPending(pendingID)
	defer unlock()

	challengeExp := time.Now().UTC().Add(s.effectiveChallengeTTL(groupCfg))
	if err := s.store.Pending.Upsert(ctx, store.PendingVerification{
		ID:          pendingID,
		ChatID:      chatID,
		UserID:      userID,
		UserChatID:  req.UserChatID,
		QueryID:     req.QueryID,
		Username:    profile.Username,
		DisplayName: profile.DisplayName(),
		Mode:        domain.ModeJoinRequest,
		Reason:      string(reason),
		Status:      store.PendingStatusActive,
		ExternalRef: externalRef,
		Result:      evalRes,
		ExpiresAt:   challengeExp,
	}); err != nil {
		s.logger.ErrorContext(ctx, "guard bot activate captcha challenge failed", "chat_id", chatID, "user_id", userID, "err", err)
		return "guard_web_captcha", externalRef
	}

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
		if isQueryIDInvalidError(err) {
			if fbErr := s.recordPendingAndInvokeFallbackLocked(ctx, FallbackRequest{
				PendingID:   pendingID,
				ChatID:      chatID,
				UserID:      userID,
				UserChatID:  req.UserChatID,
				Mode:        domain.ModeJoinRequest,
				Reason:      reason,
				GroupConfig: groupCfg,
				Profile:     profile,
				Evaluation:  evalRes,
			}); fbErr != nil {
				s.logger.WarnContext(ctx, "fallback to DM web captcha after guard query invalid failed",
					"chat_id", chatID,
					"user_id", userID,
					"err", fbErr,
				)
			}
			return "guard_fallback_dm_captcha", externalRef
		}
		return "guard_web_captcha", externalRef
	}

	s.logger.InfoContext(ctx, "guard bot miniapp launched",
		"chat_id", chatID,
		"user_id", userID,
		"external_ref", externalRef,
		"ai_enabled", aiEnabled,
		"reason", string(reason),
	)
	return "guard_web_captcha", externalRef
}
