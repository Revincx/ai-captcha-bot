package bot

import (
	"context"
	"time"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/domain"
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

// checkBotPermissions inspects the bot's own administrator permissions against the target mode.
func (s *Service) checkBotPermissions(ctx context.Context, chatID int64, mode domain.VerificationMode) []string {
	if mode == domain.ModeOff || s.botID == 0 {
		return nil
	}
	member, err := s.bot.GetChatMember(ctx, &telego.GetChatMemberParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: s.botID,
	})
	if err != nil {
		return []string{"无法获取 Bot 权限，请确认 Bot 仍在群内。"}
	}
	admin, ok := member.(*telego.ChatMemberAdministrator)
	if !ok {
		if _, isOwner := member.(*telego.ChatMemberOwner); isOwner {
			return nil
		}
		return []string{"Bot 当前不是群管理员，请先设为管理员。"}
	}

	var warnings []string
	switch mode {
	case domain.ModeJoinRequest:
		if !admin.CanInviteUsers {
			warnings = append(warnings, "join_request 模式需要开启「邀请用户 (Invite Users)」权限以审批入群申请。")
		}
	case domain.ModePostJoin:
		if !admin.CanRestrictMembers {
			warnings = append(warnings, "post_join 模式需要开启「封禁/限制用户 (Restrict Members)」权限。")
		}
	}
	if !admin.CanDeleteMessages {
		warnings = append(warnings, "建议开启「删除消息 (Delete Messages)」权限以便清理命令提示。")
	}
	return warnings
}
