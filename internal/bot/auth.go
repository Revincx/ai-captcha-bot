package bot

import (
	"context"
	"time"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
)

const adminCacheTTL = 60 * time.Second

func (s *Service) isOwner(userID int64) bool {
	_, ok := s.owners[userID]
	return ok
}

// isGroupAdmin checks whether userID (or anonymous senderChatID) is allowed to manage chatID.
func (s *Service) isGroupAdmin(ctx context.Context, chatID, userID, senderChatID int64) bool {
	if senderChatID != 0 && senderChatID == chatID {
		// Anonymous group admin message.
		return true
	}
	if userID == 0 {
		return false
	}
	if s.isOwner(userID) {
		return true
	}

	key := adminCacheKey{chatID: chatID, userID: userID}
	now := time.Now()
	s.adminCacheMu.RLock()
	cached, ok := s.adminCache[key]
	s.adminCacheMu.RUnlock()
	if ok && cached.expiresAt.After(now) {
		return cached.isAdmin
	}

	member, err := s.bot.GetChatMember(ctx, &telego.GetChatMemberParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: userID,
	})
	if err != nil {
		s.logger.Debug("getChatMember failed during admin check", "chat_id", chatID, "user_id", userID, "err", err)
		return false
	}
	status := member.MemberStatus()
	isAdmin := status == telego.MemberStatusCreator || status == telego.MemberStatusAdministrator
	s.logger.DebugContext(ctx, "admin status resolved",
		"chat_id", chatID,
		"user_id", userID,
		"status", status,
		"is_admin", isAdmin,
	)

	s.adminCacheMu.Lock()
	s.adminCache[key] = adminCacheEntry{isAdmin: isAdmin, expiresAt: now.Add(adminCacheTTL)}
	s.adminCacheMu.Unlock()
	return isAdmin
}

// checkBotPermissions inspects the bot's own administrator permissions against the target group mode.
func (s *Service) checkBotPermissions(ctx context.Context, chatID int64, mode domain.VerificationMode, loc i18n.Locale) []string {
	return s.checkBotPermissionsForChat(ctx, chatID, false, mode, loc)
}

// checkBotPermissionsForChat inspects the bot's own administrator permissions against the target chat type and mode.
func (s *Service) checkBotPermissionsForChat(ctx context.Context, chatID int64, isChannel bool, mode domain.VerificationMode, loc i18n.Locale) []string {
	return s.checkBotPermissionsForChatWithFailAction(ctx, chatID, isChannel, mode, "", loc)
}

// checkBotPermissionsForConfig inspects the bot's own administrator permissions against the chat's active config.
func (s *Service) checkBotPermissionsForConfig(ctx context.Context, cfg domain.GroupConfig, loc i18n.Locale) []string {
	return s.checkBotPermissionsForChatWithFailAction(ctx, cfg.ChatID, cfg.IsChannel(), cfg.Mode, cfg.FailAction, loc)
}

func (s *Service) checkBotPermissionsForChatWithFailAction(ctx context.Context, chatID int64, isChannel bool, mode domain.VerificationMode, failAction domain.FailAction, loc i18n.Locale) []string {
	if mode == domain.ModeOff || s.botID == 0 || s.bot == nil {
		return nil
	}
	member, err := s.bot.GetChatMember(ctx, &telego.GetChatMemberParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: s.botID,
	})
	if err != nil {
		if isChannel {
			return []string{i18n.T(loc, i18n.KeyPermFetchFailedChannel)}
		}
		return []string{i18n.T(loc, i18n.KeyPermFetchFailed)}
	}
	admin, ok := member.(*telego.ChatMemberAdministrator)
	if !ok {
		if _, isOwner := member.(*telego.ChatMemberOwner); isOwner {
			return nil
		}
		if isChannel {
			return []string{i18n.T(loc, i18n.KeyPermNotAdminChannel)}
		}
		return []string{i18n.T(loc, i18n.KeyPermNotAdmin)}
	}

	var warnings []string
	switch mode {
	case domain.ModeJoinRequest:
		if !admin.CanInviteUsers {
			if isChannel {
				warnings = append(warnings, i18n.T(loc, i18n.KeyPermNeedInviteChannel))
			} else {
				warnings = append(warnings, i18n.T(loc, i18n.KeyPermNeedInvite))
			}
		}
		if !isChannel && failAction == domain.FailActionBan && !admin.CanRestrictMembers {
			warnings = append(warnings, i18n.T(loc, i18n.KeyPermNeedRestrictJoinBan))
		}
	case domain.ModePostJoin:
		if !isChannel && !admin.CanRestrictMembers {
			warnings = append(warnings, i18n.T(loc, i18n.KeyPermNeedRestrict))
		}
	}
	if !isChannel && !admin.CanDeleteMessages {
		warnings = append(warnings, i18n.T(loc, i18n.KeyPermSuggestDelete))
	}
	return warnings
}
