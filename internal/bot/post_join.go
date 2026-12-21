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

func (s *Service) handleChatMember(ctx *th.Context, update telego.ChatMemberUpdated) error {
	if !isNewMemberJoin(update) {
		return nil
	}
	chatID := update.Chat.ID
	user := update.NewChatMember.MemberUser()
	if user.ID == s.botID || user.IsBot {
		s.logger.DebugContext(ctx, "ignoring new member join",
			"reason", "bot_or_self",
			"chat_id", chatID,
			"user_id", user.ID,
			"is_bot", user.IsBot,
		)
		return nil
	}

	groupCfg, err := s.getGroupConfig(ctx, chatID)
	if err != nil {
		s.logger.ErrorContext(ctx, "load group config failed", "chat_id", chatID, "err", err)
		return nil
	}
	// Strict mutual exclusion: never run post_join verification on join_request or off groups.
	if groupCfg.Mode != domain.ModePostJoin {
		s.logger.DebugContext(ctx, "ignoring new member join",
			"reason", "group_mode_mismatch",
			"chat_id", chatID,
			"user_id", user.ID,
			"group_mode", string(groupCfg.Mode),
		)
		return nil
	}

	// Skip when an administrator explicitly adds a member into the group.
	if update.From.ID != user.ID && s.isGroupAdmin(ctx, chatID, update.From.ID, 0) {
		s.logger.InfoContext(ctx, "skipping post_join check: member added by admin",
			"chat_id", chatID,
			"user_id", user.ID,
			"admin_id", update.From.ID,
		)
		return nil
	}

	s.logger.InfoContext(ctx, "new member joined in post_join mode",
		"chat_id", chatID,
		"chat_title", update.Chat.Title,
		"user_id", user.ID,
		"username", user.Username,
		"display_name", user.FirstName,
		"from_id", update.From.ID,
	)

	// Restrict immediately to prevent spam bursts during evaluation / captcha completion.
	if err := s.restrictMemberAll(ctx, chatID, user.ID); err != nil {
		s.logger.WarnContext(ctx, "pre-restrict new member failed", "chat_id", chatID, "user_id", user.ID, "err", err)
	} else {
		s.logger.DebugContext(ctx, "new member pre-restricted during evaluation", "chat_id", chatID, "user_id", user.ID)
	}

	// When AI evaluation is disabled (globally or via per-group ForceCaptcha), route directly to Web Captcha.
	if !s.shouldUseAI(groupCfg) {
		profile := domain.UserProfile{
			UserID:       user.ID,
			IsBot:        user.IsBot,
			FirstName:    user.FirstName,
			LastName:     user.LastName,
			Username:     user.Username,
			LanguageCode: user.LanguageCode,
			ChatID:       chatID,
			ChatTitle:    update.Chat.Title,
			JoinSource:   "post_join",
			ObservedAt:   time.Now().UTC(),
		}
		if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:   makePendingID(chatID, user.ID, domain.ModePostJoin),
			ChatID:      chatID,
			UserID:      user.ID,
			Mode:        domain.ModePostJoin,
			Reason:      FallbackReasonDirectCaptcha,
			GroupConfig: groupCfg,
			Profile:     profile,
		}); err != nil {
			s.logger.WarnContext(ctx, "direct web captcha fallback for post_join failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		_ = s.store.Audit.Insert(ctx, store.AuditEntry{
			ChatID:    chatID,
			UserID:    user.ID,
			Username:  user.Username,
			Mode:      domain.ModePostJoin,
			Verdict:   string(FallbackReasonDirectCaptcha),
			Action:    "web_captcha",
			CreatedAt: time.Now().UTC(),
		})
		s.logger.InfoContext(ctx, "post_join routed directly to web captcha",
			"chat_id", chatID,
			"user_id", user.ID,
			"username", user.Username,
		)
		return nil
	}

	profile := s.collectUserProfile(ctx, chatID, user, nil, "post_join", groupCfg.EnableAvatarImage)
	evalRes, evalErr := s.evaluator.Evaluate(ctx, groupCfg, profile, false)
	if evalErr != nil {
		return s.handlePostJoinError(ctx, groupCfg, user, profile, evalErr)
	}

	switch evalRes.Verdict {
	case domain.VerdictApprove:
		if err := s.restoreMemberPermissions(ctx, chatID, user.ID); err != nil {
			s.logger.WarnContext(ctx, "restore member permissions failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		_ = s.store.Audit.Insert(ctx, store.AuditEntry{
			ChatID:        chatID,
			UserID:        user.ID,
			Username:      user.Username,
			Mode:          domain.ModePostJoin,
			Verdict:       string(domain.VerdictApprove),
			Action:        "unrestrict",
			CompositeRisk: evalRes.CompositeRisk,
			FromCache:     evalRes.FromCache,
			Provider:      evalRes.ProviderName,
			Result:        evalRes,
			CreatedAt:     time.Now().UTC(),
		})
		s.logger.InfoContext(ctx, "post_join processed",
			"chat_id", chatID,
			"user_id", user.ID,
			"username", user.Username,
			"verdict", string(domain.VerdictApprove),
			"action", "unrestrict",
			"composite_risk", evalRes.CompositeRisk,
			"from_cache", evalRes.FromCache,
			"provider", evalRes.ProviderName,
			"reasons", evalRes.Reasons,
		)
	case domain.VerdictReject:
		act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
		if err != nil {
			s.logger.WarnContext(ctx, "apply post_join fail action failed", "chat_id", chatID, "user_id", user.ID, "action", groupCfg.FailAction, "err", err)
		}
		_ = s.store.Audit.Insert(ctx, store.AuditEntry{
			ChatID:        chatID,
			UserID:        user.ID,
			Username:      user.Username,
			Mode:          domain.ModePostJoin,
			Verdict:       string(domain.VerdictReject),
			Action:        act,
			CompositeRisk: evalRes.CompositeRisk,
			FromCache:     evalRes.FromCache,
			Provider:      evalRes.ProviderName,
			Result:        evalRes,
			CreatedAt:     time.Now().UTC(),
		})
		s.logger.InfoContext(ctx, "post_join processed",
			"chat_id", chatID,
			"user_id", user.ID,
			"username", user.Username,
			"verdict", string(domain.VerdictReject),
			"action", act,
			"composite_risk", evalRes.CompositeRisk,
			"from_cache", evalRes.FromCache,
			"provider", evalRes.ProviderName,
			"reasons", evalRes.Reasons,
		)
	case domain.VerdictBorderline:
		s.handlePostJoinBorderline(ctx, groupCfg, user, profile, evalRes)
	}
	return nil
}

func (s *Service) handlePostJoinBorderline(ctx context.Context, groupCfg domain.GroupConfig, user telego.User, profile domain.UserProfile, evalRes *domain.EvaluationResult) {
	chatID := groupCfg.ChatID
	action := "keep_pending_muted"

	switch groupCfg.BorderlineAction {
	case domain.BorderlineApprove:
		if err := s.restoreMemberPermissions(ctx, chatID, user.ID); err != nil {
			s.logger.Warn("unrestrict (borderline) failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		action = "unrestrict"
	case domain.BorderlineReject:
		act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
		if err != nil {
			s.logger.Warn("fail action (borderline) failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		action = act
	default:
		// Keep muted/restricted and invoke pluggable FallbackHandler hook (e.g. Mini App CAPTCHA).
		if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:   makePendingID(chatID, user.ID, domain.ModePostJoin),
			ChatID:      chatID,
			UserID:      user.ID,
			Mode:        domain.ModePostJoin,
			Reason:      FallbackReasonBorderline,
			GroupConfig: groupCfg,
			Profile:     profile,
			Evaluation:  evalRes,
		}); err != nil {
			s.logger.Warn("record pending post_join failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
	}

	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:        chatID,
		UserID:        user.ID,
		Username:      user.Username,
		Mode:          domain.ModePostJoin,
		Verdict:       string(domain.VerdictBorderline),
		Action:        action,
		CompositeRisk: evalRes.CompositeRisk,
		FromCache:     evalRes.FromCache,
		Provider:      evalRes.ProviderName,
		Result:        evalRes,
		CreatedAt:     time.Now().UTC(),
	})
	s.logger.InfoContext(ctx, "post_join processed",
		"chat_id", chatID,
		"user_id", user.ID,
		"username", user.Username,
		"verdict", string(domain.VerdictBorderline),
		"action", action,
		"composite_risk", evalRes.CompositeRisk,
		"from_cache", evalRes.FromCache,
		"provider", evalRes.ProviderName,
		"reasons", evalRes.Reasons,
	)
}

func (s *Service) handlePostJoinError(ctx context.Context, groupCfg domain.GroupConfig, user telego.User, profile domain.UserProfile, evalErr error) error {
	chatID := groupCfg.ChatID
	reason := FallbackReasonAPIError
	if errors.Is(evalErr, context.DeadlineExceeded) {
		reason = FallbackReasonTimeout
	}
	s.logger.Warn("AI evaluation failed for post_join", "chat_id", chatID, "user_id", user.ID, "reason", reason, "err", evalErr)

	action := "keep_pending_muted"
	switch groupCfg.ErrorPolicy {
	case domain.ErrorPolicyFailOpen:
		_ = s.restoreMemberPermissions(ctx, chatID, user.ID)
		action = "fail_open_unrestrict"
	case domain.ErrorPolicyFailClosed:
		act, _ := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
		action = "fail_closed_" + act
	default:
		_ = s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:   makePendingID(chatID, user.ID, domain.ModePostJoin),
			ChatID:      chatID,
			UserID:      user.ID,
			Mode:        domain.ModePostJoin,
			Reason:      reason,
			GroupConfig: groupCfg,
			Profile:     profile,
			Err:         evalErr,
		})
	}

	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:    chatID,
		UserID:    user.ID,
		Username:  user.Username,
		Mode:      domain.ModePostJoin,
		Verdict:   string(reason),
		Action:    action,
		CreatedAt: time.Now().UTC(),
	})
	s.logger.InfoContext(ctx, "post_join processed",
		"chat_id", chatID,
		"user_id", user.ID,
		"username", user.Username,
		"verdict", string(reason),
		"action", action,
	)
	return nil
}

// isNewMemberJoin reports true iff update transitions a user from outside the group into membership.
func isNewMemberJoin(update telego.ChatMemberUpdated) bool {
	if update.OldChatMember == nil || update.NewChatMember == nil {
		return false
	}
	oldStatus := update.OldChatMember.MemberStatus()
	newStatus := update.NewChatMember.MemberStatus()

	wasMember := oldStatus == telego.MemberStatusMember ||
		oldStatus == telego.MemberStatusAdministrator ||
		oldStatus == telego.MemberStatusCreator
	if oldStatus == telego.MemberStatusRestricted {
		if r, ok := update.OldChatMember.(*telego.ChatMemberRestricted); ok {
			wasMember = r.IsMember
		}
	}

	isMember := newStatus == telego.MemberStatusMember
	if newStatus == telego.MemberStatusRestricted {
		if r, ok := update.NewChatMember.(*telego.ChatMemberRestricted); ok {
			isMember = r.IsMember
		}
	}
	return !wasMember && isMember
}

func (s *Service) restrictMemberAll(ctx context.Context, chatID, userID int64) error {
	f := false
	return s.bot.RestrictChatMember(ctx, &telego.RestrictChatMemberParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: userID,
		Permissions: telego.ChatPermissions{
			CanSendMessages:       &f,
			CanSendAudios:         &f,
			CanSendDocuments:      &f,
			CanSendPhotos:         &f,
			CanSendVideos:         &f,
			CanSendVideoNotes:     &f,
			CanSendVoiceNotes:     &f,
			CanSendPolls:          &f,
			CanSendOtherMessages:  &f,
			CanAddWebPagePreviews: &f,
			CanChangeInfo:         &f,
			CanInviteUsers:        &f,
			CanPinMessages:        &f,
			CanManageTopics:       &f,
		},
	})
}

func (s *Service) restoreMemberPermissions(ctx context.Context, chatID, userID int64) error {
	var perms telego.ChatPermissions
	if fullInfo, err := s.bot.GetChat(ctx, &telego.GetChatParams{ChatID: telego.ChatID{ID: chatID}}); err == nil && fullInfo != nil && fullInfo.Permissions != nil {
		perms = *fullInfo.Permissions
	} else {
		tr := true
		perms = telego.ChatPermissions{
			CanSendMessages:       &tr,
			CanSendAudios:         &tr,
			CanSendDocuments:      &tr,
			CanSendPhotos:         &tr,
			CanSendVideos:         &tr,
			CanSendVideoNotes:     &tr,
			CanSendVoiceNotes:     &tr,
			CanSendPolls:          &tr,
			CanSendOtherMessages:  &tr,
			CanAddWebPagePreviews: &tr,
		}
	}
	return s.bot.RestrictChatMember(ctx, &telego.RestrictChatMemberParams{
		ChatID:      telego.ChatID{ID: chatID},
		UserID:      userID,
		Permissions: perms,
	})
}

func (s *Service) applyPostJoinFailAction(ctx context.Context, chatID, userID int64, action domain.FailAction) (string, error) {
	switch action {
	case domain.FailActionBan:
		err := s.bot.BanChatMember(ctx, &telego.BanChatMemberParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		})
		return "ban", err
	case domain.FailActionMute:
		err := s.restrictMemberAll(ctx, chatID, userID)
		return "mute", err
	default: // kick
		if err := s.bot.BanChatMember(ctx, &telego.BanChatMemberParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: userID,
		}); err != nil {
			return "kick", err
		}
		err := s.bot.UnbanChatMember(ctx, &telego.UnbanChatMemberParams{
			ChatID:       telego.ChatID{ID: chatID},
			UserID:       userID,
			OnlyIfBanned: true,
		})
		return "kick", err
	}
}
