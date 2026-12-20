package bot

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

func (s *Service) handleStartCommand(ctx *th.Context, msg telego.Message) error {
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) > 0 && strings.HasPrefix(args[0], "cfg_") && msg.Chat.Type == telego.ChatTypePrivate {
		targetID, err := strconv.ParseInt(strings.TrimPrefix(args[0], "cfg_"), 10, 64)
		if err == nil && msg.From != nil {
			if !s.isGroupAdmin(ctx, targetID, msg.From.ID, 0) {
				s.replyHTML(ctx, msg, "⛔ 你不是该群管理员，无法配置该群。")
				return nil
			}
			cfg, err := s.getGroupConfig(ctx, targetID)
			if err != nil {
				s.replyHTML(ctx, msg, "读取群配置失败。")
				return nil
			}
			text, kb := s.renderMenuPage(ctx, cfg, "home", false)
			_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
			s.logger.InfoContext(ctx, "admin opened private settings via deep link", "chat_id", targetID, "actor_id", msg.From.ID)
			return nil
		}
	}

	s.replyHTML(ctx, msg,
		"<b>👋 AI Captcha Bot</b>\n"+
			"基于 Gemini Decisions 2 API 的 Telegram 入群验证机器人。\n\n"+
			"• 将 Bot 加入群组并授予管理员权限\n"+
			"• 在群内发送 /settings 打开按钮配置面板\n"+
			"• 支持 <code>join_request</code> 与 <code>post_join</code> 两种互斥验证模式\n"+
			"• 使用 /help 查看完整命令说明")
	return nil
}

func (s *Service) handleHelpCommand(ctx *th.Context, msg telego.Message) error {
	s.replyHTML(ctx, msg,
		"<b>📖 命令与权限说明</b>\n\n"+
			"<b>管理员命令</b>\n"+
			"/settings 或 /config — 打开交互式按钮配置面板\n"+
			"/mode [off|join_request|post_join] — 查看或互斥切换验证模式\n"+
			"/status — 查看当前群配置、Provider、缓存与近 24h 统计\n"+
			"/check [user_id] — 回复用户消息或指定 ID 试运行多维度打分\n"+
			"/cache [stats|clear [user_id]] — 查看或清空本群/指定用户缓存\n"+
			"/setlang &lt;zh,en,ja|add ...|del ...|off&gt; — 设置允许的多语言列表（匹配其一即放行）\n"+
			"/setprompt &lt;规则文本|clear&gt; — 设置本群自定义补充规则\n\n"+
			"<b>所需管理员权限</b>\n"+
			"• <code>join_request</code>: 邀请用户 (Invite Users)\n"+
			"• <code>post_join</code>: 限制/封禁用户 (Restrict Members)\n"+
			"• 建议均开启「删除消息 (Delete Messages)」")
	return nil
}

func (s *Service) handleSettingsCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		s.replyHTML(ctx, msg, "读取群配置失败。")
		return nil
	}
	isGroup := msg.Chat.Type != telego.ChatTypePrivate
	text, kb := s.renderMenuPage(ctx, cfg, "home", isGroup)
	_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
	s.logger.InfoContext(ctx, "admin opened settings menu", "chat_id", msg.Chat.ID, "actor_id", msgActorID(msg))
	return nil
}

func (s *Service) handleModeCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		s.replyHTML(ctx, msg, "读取群配置失败。")
		return nil
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		warnings := s.checkBotPermissions(ctx, msg.Chat.ID, cfg.Mode)
		var sb strings.Builder
		fmt.Fprintf(&sb, "当前验证模式: <b>%s</b>\n", formatModeShort(cfg.Mode))
		sb.WriteString("可选值: <code>off</code> | <code>join_request</code> | <code>post_join</code>（同一群严格互斥）")
		if len(warnings) > 0 {
			sb.WriteString("\n\n<b>⚠️ 权限提醒</b>\n")
			for _, w := range warnings {
				fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
			}
		}
		s.replyHTML(ctx, msg, sb.String())
		return nil
	}

	target := domain.VerificationMode(strings.ToLower(strings.TrimSpace(args[0])))
	if !target.Valid() {
		s.replyHTML(ctx, msg, "无效模式，请使用: <code>off</code>、<code>join_request</code> 或 <code>post_join</code>。")
		return nil
	}
	oldMode := cfg.Mode
	cfg, err = s.store.Groups.SetMode(ctx, cfg, target)
	if err != nil {
		s.replyHTML(ctx, msg, "切换模式失败。")
		return nil
	}
	warnings := s.checkBotPermissions(ctx, msg.Chat.ID, cfg.Mode)
	s.logger.InfoContext(ctx, "group mode changed via command",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"old_mode", string(oldMode),
		"new_mode", string(cfg.Mode),
		"perm_warnings", len(warnings),
	)
	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ 已切换本群验证模式为: <b>%s</b>\n", formatModeShort(cfg.Mode))
	if len(warnings) > 0 {
		sb.WriteString("\n<b>⚠️ 权限提醒</b>\n")
		for _, w := range warnings {
			fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
		}
	}
	s.replyHTML(ctx, msg, sb.String())
	return nil
}

func (s *Service) handleStatusCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		s.replyHTML(ctx, msg, "读取群配置失败。")
		return nil
	}
	prov := s.evaluator.ResolveProvider(cfg)
	cacheCount := 0
	if s.cache != nil {
		cacheCount, _ = s.cache.GroupEntryCount(ctx, msg.Chat.ID)
	}
	pendingCount, _ := s.store.Pending.CountActiveByGroup(ctx, msg.Chat.ID)
	stats, _ := s.store.Audit.StatsSince(ctx, msg.Chat.ID, time.Now().UTC().Add(-24*time.Hour))
	warnings := s.checkBotPermissions(ctx, msg.Chat.ID, cfg.Mode)

	s.logger.InfoContext(ctx, "admin checked group status", "chat_id", msg.Chat.ID, "actor_id", msgActorID(msg))
	s.replyHTML(ctx, msg, FormatStatusReport(cfg, prov.Name(), prov.Model(), cacheCount, pendingCount, stats, warnings))
	return nil
}

func (s *Service) handleCheckCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		s.replyHTML(ctx, msg, "读取群配置失败。")
		return nil
	}

	var targetUser telego.User
	_, _, args := tu.ParseCommand(msg.Text)
	switch {
	case msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil:
		targetUser = *msg.ReplyToMessage.From
	case len(args) > 0:
		uid, parseErr := strconv.ParseInt(args[0], 10, 64)
		if parseErr != nil {
			s.replyHTML(ctx, msg, "用法: 回复某用户消息发送 /check，或发送 <code>/check &lt;user_id&gt;</code>。")
			return nil
		}
		targetUser.ID = uid
		if member, err := s.bot.GetChatMember(ctx, &telego.GetChatMemberParams{
			ChatID: telego.ChatID{ID: msg.Chat.ID},
			UserID: uid,
		}); err == nil && member != nil {
			targetUser = member.MemberUser()
		} else if fullInfo, err := s.bot.GetChat(ctx, &telego.GetChatParams{ChatID: telego.ChatID{ID: uid}}); err == nil && fullInfo != nil {
			targetUser.FirstName = fullInfo.FirstName
			targetUser.LastName = fullInfo.LastName
			targetUser.Username = fullInfo.Username
		}
	default:
		s.replyHTML(ctx, msg, "用法: 回复某用户消息发送 /check，或发送 <code>/check &lt;user_id&gt;</code>。")
		return nil
	}

	profile := s.collectUserProfile(ctx, msg.Chat.ID, targetUser, nil, "manual_check", cfg.EnableAvatarImage)
	res, err := s.evaluator.Evaluate(ctx, cfg, profile, false)
	if err != nil {
		s.logger.WarnContext(ctx, "manual user check failed",
			"chat_id", msg.Chat.ID,
			"actor_id", msgActorID(msg),
			"target_user_id", targetUser.ID,
			"err", err,
		)
		s.replyHTML(ctx, msg, fmt.Sprintf("⚠️ 评估失败: <code>%s</code>", html.EscapeString(err.Error())))
		return nil
	}
	s.logger.InfoContext(ctx, "admin ran manual user check",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"target_user_id", targetUser.ID,
		"verdict", string(res.Verdict),
		"composite_risk", res.CompositeRisk,
		"from_cache", res.FromCache,
	)
	s.replyHTML(ctx, msg, FormatEvaluationReport(profile, res))
	return nil
}

func (s *Service) handleCacheCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 || strings.EqualFold(args[0], "stats") {
		cfg, _ := s.getGroupConfig(ctx, msg.Chat.ID)
		count := 0
		if s.cache != nil {
			count, _ = s.cache.GroupEntryCount(ctx, msg.Chat.ID)
		}
		keyMode := ""
		if s.cache != nil {
			keyMode = s.cache.KeyMode()
		}
		s.replyHTML(ctx, msg, fmt.Sprintf(
			"<b>🗄️ 缓存状态</b>\n开关: %s | TTL: %s | Key 模式: <code>%s</code>\n本群活跃缓存条数: <b>%d</b>\n\n清理命令:\n<code>/cache clear</code> — 清空本群\n<code>/cache clear &lt;user_id&gt;</code> — 清空指定用户",
			boolCN(cfg.CacheEnabled), formatTTL(cfg.CacheTTLSec), html.EscapeString(keyMode), count,
		))
		return nil
	}
	if strings.EqualFold(args[0], "clear") {
		if s.cache == nil {
			s.replyHTML(ctx, msg, "缓存未启用。")
			return nil
		}
		if len(args) >= 2 {
			uid, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				s.replyHTML(ctx, msg, "无效 user_id。")
				return nil
			}
			n, err := s.cache.InvalidateUser(ctx, msg.Chat.ID, uid)
			if err != nil {
				s.replyHTML(ctx, msg, "清理缓存失败。")
				return nil
			}
			s.logger.InfoContext(ctx, "admin cleared cache",
				"chat_id", msg.Chat.ID,
				"actor_id", msgActorID(msg),
				"target_user_id", uid,
				"removed", n,
			)
			s.replyHTML(ctx, msg, fmt.Sprintf("✅ 已清理用户 <code>%d</code> 的缓存 (%d 条)。", uid, n))
			return nil
		}
		n, err := s.cache.InvalidateGroup(ctx, msg.Chat.ID)
		if err != nil {
			s.replyHTML(ctx, msg, "清理缓存失败。")
			return nil
		}
		s.logger.InfoContext(ctx, "admin cleared cache",
			"chat_id", msg.Chat.ID,
			"actor_id", msgActorID(msg),
			"target_user_id", 0,
			"removed", n,
		)
		s.replyHTML(ctx, msg, fmt.Sprintf("✅ 已清空本群缓存 (%d 条)。", n))
		return nil
	}
	s.replyHTML(ctx, msg, "用法: <code>/cache stats</code> | <code>/cache clear [user_id]</code>")
	return nil
}

func (s *Service) handleSetLangCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		s.replyHTML(ctx, msg, "读取群配置失败。")
		return nil
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		s.replyHTML(ctx, msg, fmt.Sprintf(
			"当前允许语言: %s\n\n用法（匹配任意一种即放行）:\n"+
				"• <code>/setlang zh,en,ja</code> 或 <code>/setlang zh en ja</code>（覆盖设置）\n"+
				"• <code>/setlang add ko,fr</code> 或 <code>/setlang +ko</code>（增量添加）\n"+
				"• <code>/setlang del ru</code> 或 <code>/setlang -ru</code>（增量移除）\n"+
				"• <code>/setlang off</code>（清空，不限语言）",
			formatLangs(cfg.AllowedLanguages),
		))
		return nil
	}

	joined := strings.TrimSpace(strings.Join(args, " "))
	lowerJoined := strings.ToLower(joined)
	first := strings.ToLower(strings.TrimSpace(args[0]))

	switch {
	case lowerJoined == "off" || lowerJoined == "clear" || lowerJoined == "none" || lowerJoined == "all":
		cfg.AllowedLanguages = nil
	case first == "add" && len(args) >= 2:
		toAdd := domain.ParseLanguageInput(strings.Join(args[1:], " "))
		if len(toAdd) == 0 {
			s.replyHTML(ctx, msg, "未能识别有效的语言代码，例如: <code>/setlang add ja,ko</code>")
			return nil
		}
		cfg.AllowedLanguages = domain.AddAllowedLanguages(cfg.AllowedLanguages, toAdd)
	case (first == "del" || first == "remove" || first == "rm") && len(args) >= 2:
		toDel := domain.ParseLanguageInput(strings.Join(args[1:], " "))
		if len(toDel) == 0 {
			s.replyHTML(ctx, msg, "未能识别有效的语言代码，例如: <code>/setlang del ru</code>")
			return nil
		}
		cfg.AllowedLanguages = domain.RemoveAllowedLanguages(cfg.AllowedLanguages, toDel)
	case hasSignedLangTokens(args):
		updated := cfg.AllowedLanguages
		var matchedAny bool
		for _, tok := range args {
			t := strings.TrimSpace(tok)
			switch {
			case strings.HasPrefix(t, "+"):
				codes := domain.ParseLanguageInput(strings.TrimPrefix(t, "+"))
				if len(codes) > 0 {
					updated = domain.AddAllowedLanguages(updated, codes)
					matchedAny = true
				}
			case strings.HasPrefix(t, "-"):
				codes := domain.ParseLanguageInput(strings.TrimPrefix(t, "-"))
				if len(codes) > 0 {
					updated = domain.RemoveAllowedLanguages(updated, codes)
					matchedAny = true
				}
			}
		}
		if !matchedAny {
			s.replyHTML(ctx, msg, "未能识别有效的语言代码，例如: <code>/setlang +ja -ru</code>")
			return nil
		}
		cfg.AllowedLanguages = updated
	default:
		langs := domain.ParseLanguageInput(joined)
		if len(langs) == 0 {
			s.replyHTML(ctx, msg, "未能识别有效的语言代码，示例: <code>/setlang zh,en,ja</code> 或 <code>/setlang off</code>")
			return nil
		}
		cfg.AllowedLanguages = langs
	}
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, "保存语言设置失败。")
		return nil
	}
	s.logger.InfoContext(ctx, "group allowed languages updated",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"allowed_languages", cfg.AllowedLanguages,
	)
	s.replyHTML(ctx, msg, fmt.Sprintf("✅ 允许语言已更新为: %s", formatLangs(cfg.AllowedLanguages)))
	return nil
}

func (s *Service) handleSetPromptCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		s.replyHTML(ctx, msg, "读取群配置失败。")
		return nil
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		cur := "未设置"
		if cfg.CustomRules != "" {
			cur = html.EscapeString(cfg.CustomRules)
		}
		s.replyHTML(ctx, msg, fmt.Sprintf("当前自定义规则: <i>%s</i>\n用法: <code>/setprompt 规则文本</code> 或 <code>/setprompt clear</code>", cur))
		return nil
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if strings.EqualFold(text, "clear") || strings.EqualFold(text, "off") {
		cfg.CustomRules = ""
	} else {
		if len([]rune(text)) > 600 {
			s.replyHTML(ctx, msg, "规则文本请控制在 600 字以内。")
			return nil
		}
		cfg.CustomRules = text
	}
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, "保存规则失败。")
		return nil
	}
	s.logger.InfoContext(ctx, "group custom rules updated",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"rules_len", len([]rune(cfg.CustomRules)),
	)
	if cfg.CustomRules == "" {
		s.replyHTML(ctx, msg, "✅ 已清除本群自定义规则。")
	} else {
		s.replyHTML(ctx, msg, fmt.Sprintf("✅ 已更新本群自定义规则:\n<i>%s</i>", html.EscapeString(cfg.CustomRules)))
	}
	return nil
}

func (s *Service) requireGroupAdmin(ctx context.Context, msg telego.Message) bool {
	if msg.Chat.Type == telego.ChatTypePrivate {
		s.replyHTML(ctx, msg, "请在群组内使用该命令，或在群内发送 /settings 后点击「在私聊中配置」。")
		return false
	}
	var userID int64
	if msg.From != nil {
		userID = msg.From.ID
	}
	var senderChatID int64
	if msg.SenderChat != nil {
		senderChatID = msg.SenderChat.ID
	}
	if !s.isGroupAdmin(ctx, msg.Chat.ID, userID, senderChatID) {
		s.logger.WarnContext(ctx, "unauthorized admin command rejected",
			"chat_id", msg.Chat.ID,
			"user_id", userID,
			"text", msg.Text,
		)
		s.replyHTML(ctx, msg, "⛔ 仅群管理员可使用此命令。")
		return false
	}
	return true
}

func hasSignedLangTokens(args []string) bool {
	for _, tok := range args {
		t := strings.TrimSpace(tok)
		if !strings.HasPrefix(t, "+") && !strings.HasPrefix(t, "-") {
			return false
		}
	}
	return len(args) > 0
}

func msgActorID(msg telego.Message) int64 {
	if msg.From != nil {
		return msg.From.ID
	}
	return 0
}

func (s *Service) replyHTML(ctx context.Context, msg telego.Message, text string) {
	_, _ = s.bot.SendMessage(ctx,
		tu.Message(tu.ID(msg.Chat.ID), text).
			WithParseMode(telego.ModeHTML).
			WithReplyParameters(&telego.ReplyParameters{MessageID: msg.MessageID}),
	)
}
