package bot

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

// encodeMenuCB formats a compact callback data string strictly <= 64 bytes: m:<chatID>:<page>:<op>.
func encodeMenuCB(chatID int64, page, op string) string {
	return fmt.Sprintf("m:%d:%s:%s", chatID, page, op)
}

func parseMenuCB(data string) (chatID int64, page, op string, ok bool) {
	parts := strings.SplitN(data, ":", 4)
	if len(parts) != 4 || parts[0] != "m" {
		return 0, "", "", false
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, "", "", false
	}
	return id, parts[2], parts[3], true
}

func (s *Service) handleMenuCallback(ctx *th.Context, query telego.CallbackQuery) error {
	chatID, page, op, ok := parseMenuCB(query.Data)
	if !ok {
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText("无效操作"))
		return nil
	}
	if !s.isGroupAdmin(ctx, chatID, query.From.ID, 0) {
		s.logger.WarnContext(ctx, "unauthorized menu callback rejected",
			"chat_id", chatID,
			"user_id", query.From.ID,
			"page", page,
			"op", op,
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText("仅群管理员可操作").WithShowAlert())
		return nil
	}

	if page == "close" {
		s.logger.DebugContext(ctx, "menu callback handled",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"page", page,
			"op", op,
			"toast", "已关闭",
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText("已关闭"))
		if msg := query.Message.Message(); msg != nil {
			_ = s.bot.DeleteMessage(ctx, &telego.DeleteMessageParams{
				ChatID:    tu.ID(msg.Chat.ID),
				MessageID: msg.MessageID,
			})
		}
		return nil
	}

	cfg, err := s.getGroupConfig(ctx, chatID)
	if err != nil {
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText("读取配置失败").WithShowAlert())
		return nil
	}

	toast, changed := s.applyMenuOp(ctx, &cfg, page, op)
	if changed {
		if err := s.store.Groups.Save(ctx, cfg); err != nil {
			_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText("保存失败").WithShowAlert())
			return nil
		}
		s.logger.InfoContext(ctx, "group config updated via menu",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"page", page,
			"op", op,
			"toast", toast,
			"mode", string(cfg.Mode),
		)
	} else {
		s.logger.DebugContext(ctx, "menu callback handled",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"page", page,
			"op", op,
			"toast", toast,
		)
	}

	msg := query.Message.Message()
	isGroup := msg != nil && msg.Chat.Type != telego.ChatTypePrivate
	nextPage := page
	if page == "nav" {
		nextPage = op
	}
	text, kb := s.renderMenuPage(ctx, cfg, nextPage, isGroup)

	if msg != nil {
		_, _ = s.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
			ChatID:      tu.ID(msg.Chat.ID),
			MessageID:   msg.MessageID,
			Text:        text,
			ParseMode:   telego.ModeHTML,
			ReplyMarkup: kb,
		})
	}
	_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(toast))
	return nil
}

func (s *Service) applyMenuOp(ctx context.Context, cfg *domain.GroupConfig, page, op string) (toast string, changed bool) {
	switch page {
	case "mode":
		switch op {
		case "off":
			cfg.Mode = domain.ModeOff
			return "已关闭验证", true
		case "jr":
			cfg.Mode = domain.ModeJoinRequest
			return "已切换为入群申请模式", true
		case "pj":
			cfg.Mode = domain.ModePostJoin
			return "已切换为加入后验证模式", true
		}
	case "thresh":
		switch op {
		case "p_rel":
			_ = cfg.ApplyPreset("relaxed")
			return "已应用：宽松", true
		case "p_bal":
			_ = cfg.ApplyPreset("balanced")
			return "已应用：标准", true
		case "p_str":
			_ = cfg.ApplyPreset("strict")
			return "已应用：严格", true
		case "sp-":
			cfg.SpamRejectThreshold = domain.ClampThreshold(cfg.SpamRejectThreshold - 0.05)
			return fmt.Sprintf("Spam 阈值 %.2f", cfg.SpamRejectThreshold), true
		case "sp+":
			cfg.SpamRejectThreshold = domain.ClampThreshold(cfg.SpamRejectThreshold + 0.05)
			return fmt.Sprintf("Spam 阈值 %.2f", cfg.SpamRejectThreshold), true
		case "bt-":
			cfg.CrawlingBotRejectThreshold = domain.ClampThreshold(cfg.CrawlingBotRejectThreshold - 0.05)
			return fmt.Sprintf("Bot 阈值 %.2f", cfg.CrawlingBotRejectThreshold), true
		case "bt+":
			cfg.CrawlingBotRejectThreshold = domain.ClampThreshold(cfg.CrawlingBotRejectThreshold + 0.05)
			return fmt.Sprintf("Bot 阈值 %.2f", cfg.CrawlingBotRejectThreshold), true
		case "cp-":
			cfg.CompositeRejectThreshold = domain.ClampThreshold(cfg.CompositeRejectThreshold - 0.05)
			return fmt.Sprintf("综合拒绝 %.2f", cfg.CompositeRejectThreshold), true
		case "cp+":
			cfg.CompositeRejectThreshold = domain.ClampThreshold(cfg.CompositeRejectThreshold + 0.05)
			return fmt.Sprintf("综合拒绝 %.2f", cfg.CompositeRejectThreshold), true
		case "bl-":
			cfg.BorderlineThreshold = domain.ClampThreshold(cfg.BorderlineThreshold - 0.05)
			return fmt.Sprintf("灰区阈值 %.2f", cfg.BorderlineThreshold), true
		case "bl+":
			cfg.BorderlineThreshold = domain.ClampThreshold(cfg.BorderlineThreshold + 0.05)
			return fmt.Sprintf("灰区阈值 %.2f", cfg.BorderlineThreshold), true
		case "lg-":
			cfg.LanguageMismatchThreshold = domain.ClampThreshold(cfg.LanguageMismatchThreshold - 0.05)
			return fmt.Sprintf("语言不匹配 %.2f", cfg.LanguageMismatchThreshold), true
		case "lg+":
			cfg.LanguageMismatchThreshold = domain.ClampThreshold(cfg.LanguageMismatchThreshold + 0.05)
			return fmt.Sprintf("语言不匹配 %.2f", cfg.LanguageMismatchThreshold), true
		}
	case "dims":
		switch op {
		case "sp":
			cfg.EnableSpam = !cfg.EnableSpam
			return "已切换 Spam 检测", true
		case "bt":
			cfg.EnableCrawlingBot = !cfg.EnableCrawlingBot
			return "已切换 Crawling Bot 检测", true
		case "lg":
			cfg.EnableLanguage = !cfg.EnableLanguage
			return "已切换语言匹配", true
		case "au":
			cfg.EnableAuthenticity = !cfg.EnableAuthenticity
			return "已切换真实度评分", true
		case "av":
			cfg.EnableAvatarImage = !cfg.EnableAvatarImage
			return "已切换头像检测", true
		}
	case "act":
		switch op {
		case "fk":
			cfg.FailAction = domain.FailActionKick
			return "post_join 拒绝动作: kick", true
		case "fb":
			cfg.FailAction = domain.FailActionBan
			return "post_join 拒绝动作: ban", true
		case "fm":
			cfg.FailAction = domain.FailActionMute
			return "post_join 拒绝动作: mute", true
		case "bp":
			cfg.BorderlineAction = domain.BorderlinePending
			return "灰区: pending", true
		case "br":
			cfg.BorderlineAction = domain.BorderlineReject
			return "灰区: reject", true
		case "ba":
			cfg.BorderlineAction = domain.BorderlineApprove
			return "灰区: approve", true
		case "ep":
			cfg.ErrorPolicy = domain.ErrorPolicyPending
			return "异常: pending", true
		case "eo":
			cfg.ErrorPolicy = domain.ErrorPolicyFailOpen
			return "异常: fail_open", true
		case "ec":
			cfg.ErrorPolicy = domain.ErrorPolicyFailClosed
			return "异常: fail_closed", true
		}
	case "lc":
		if strings.HasPrefix(op, "t_") {
			code := strings.TrimPrefix(op, "t_")
			if norm := domain.NormalizeLanguageCode(code); norm != "" {
				updated, added := domain.ToggleAllowedLanguage(cfg.AllowedLanguages, norm)
				cfg.AllowedLanguages = updated
				if added {
					return "已添加语言: " + domain.LanguageLabel(norm), true
				}
				return "已移除语言: " + domain.LanguageLabel(norm), true
			}
			return "无效语言代码", false
		}
		switch op {
		case "l_off":
			cfg.AllowedLanguages = nil
			return "语言限制: 不限", true
		case "ct":
			cfg.CacheEnabled = !cfg.CacheEnabled
			return "已切换缓存开关", true
		case "ttl":
			ttls := []int{600, 3600, 21600, 86400, 604800}
			next := ttls[0]
			for i, v := range ttls {
				if v == cfg.CacheTTLSec && i+1 < len(ttls) {
					next = ttls[i+1]
					break
				}
			}
			cfg.CacheTTLSec = next
			return "缓存 TTL: " + formatTTL(next), true
		case "clr":
			if s.cache != nil {
				n, _ := s.cache.InvalidateGroup(ctx, cfg.ChatID)
				return fmt.Sprintf("已清空 %d 条缓存", n), false
			}
			return "缓存未启用", false
		}
	case "prov":
		if s.cfg.AI.AllowGroupProviderOverride {
			if op == "default" {
				cfg.ProviderName = ""
				return "已恢复默认 Provider", true
			}
			if _, ok := s.registry.Get(op); ok {
				cfg.ProviderName = op
				return "已切换 Provider: " + op, true
			}
		}
	}
	return "", false
}

func (s *Service) renderMenuPage(ctx context.Context, cfg domain.GroupConfig, page string, isGroup bool) (string, *telego.InlineKeyboardMarkup) {
	id := cfg.ChatID
	prov := s.evaluator.ResolveProvider(cfg)
	backRow := tu.InlineKeyboardRow(
		tu.InlineKeyboardButton("⬅️ 返回主菜单").WithCallbackData(encodeMenuCB(id, "nav", "home")),
		tu.InlineKeyboardButton("✖️ 关闭").WithCallbackData(encodeMenuCB(id, "close", "x")),
	)

	switch page {
	case "mode":
		warnings := s.checkBotPermissions(ctx, id, cfg.Mode)
		var sb strings.Builder
		sb.WriteString("<b>🔀 选择验证模式（严格互斥）</b>\n")
		sb.WriteString("同一个群同一时刻只能启用其中一种模式。\n")
		fmt.Fprintf(&sb, "\n当前模式: <b>%s</b>\n", formatModeShort(cfg.Mode))
		if len(warnings) > 0 {
			sb.WriteString("\n<b>⚠️ 权限提醒</b>\n")
			for _, w := range warnings {
				fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
			}
		}
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.Mode == domain.ModeOff, "关闭 (off)")).WithCallbackData(encodeMenuCB(id, "mode", "off"))),
			tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.Mode == domain.ModeJoinRequest, "入群申请审批 (join_request)")).WithCallbackData(encodeMenuCB(id, "mode", "jr"))),
			tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.Mode == domain.ModePostJoin, "加入后验证 (post_join)")).WithCallbackData(encodeMenuCB(id, "mode", "pj"))),
			backRow,
		)
		return sb.String(), kb

	case "thresh":
		text := fmt.Sprintf(
			"<b>🎯 阈值与预设</b>\n"+
				"• Spam 拒绝: <code>%.2f</code>\n"+
				"• Crawling Bot 拒绝: <code>%.2f</code>\n"+
				"• 综合拒绝: <code>%.2f</code>\n"+
				"• 灰区待审: <code>%.2f</code>\n"+
				"• 语言不匹配拒绝: <code>%.2f</code>",
			cfg.SpamRejectThreshold, cfg.CrawlingBotRejectThreshold,
			cfg.CompositeRejectThreshold, cfg.BorderlineThreshold, cfg.LanguageMismatchThreshold,
		)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("宽松").WithCallbackData(encodeMenuCB(id, "thresh", "p_rel")),
				tu.InlineKeyboardButton("标准").WithCallbackData(encodeMenuCB(id, "thresh", "p_bal")),
				tu.InlineKeyboardButton("严格").WithCallbackData(encodeMenuCB(id, "thresh", "p_str")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("Spam -").WithCallbackData(encodeMenuCB(id, "thresh", "sp-")),
				tu.InlineKeyboardButton("Spam +").WithCallbackData(encodeMenuCB(id, "thresh", "sp+")),
				tu.InlineKeyboardButton("Bot -").WithCallbackData(encodeMenuCB(id, "thresh", "bt-")),
				tu.InlineKeyboardButton("Bot +").WithCallbackData(encodeMenuCB(id, "thresh", "bt+")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("综合 -").WithCallbackData(encodeMenuCB(id, "thresh", "cp-")),
				tu.InlineKeyboardButton("综合 +").WithCallbackData(encodeMenuCB(id, "thresh", "cp+")),
				tu.InlineKeyboardButton("灰区 -").WithCallbackData(encodeMenuCB(id, "thresh", "bl-")),
				tu.InlineKeyboardButton("灰区 +").WithCallbackData(encodeMenuCB(id, "thresh", "bl+")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("语言不匹配 -").WithCallbackData(encodeMenuCB(id, "thresh", "lg-")),
				tu.InlineKeyboardButton("语言不匹配 +").WithCallbackData(encodeMenuCB(id, "thresh", "lg+")),
			),
			backRow,
		)
		return text, kb

	case "dims":
		text := "<b>🧩 评分维度开关</b>\n点击按钮开启或关闭对应 Gemini Decision 2 维度："
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.EnableSpam, "Spamming")).WithCallbackData(encodeMenuCB(id, "dims", "sp")),
				tu.InlineKeyboardButton(toggle(cfg.EnableCrawlingBot, "Crawling Bot")).WithCallbackData(encodeMenuCB(id, "dims", "bt")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.EnableLanguage, "语言匹配")).WithCallbackData(encodeMenuCB(id, "dims", "lg")),
				tu.InlineKeyboardButton(toggle(cfg.EnableAuthenticity, "资料真实度")).WithCallbackData(encodeMenuCB(id, "dims", "au")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.EnableAvatarImage, "头像图片检测")).WithCallbackData(encodeMenuCB(id, "dims", "av")),
			),
			backRow,
		)
		return text, kb

	case "act":
		text := fmt.Sprintf(
			"<b>⚡ 处置策略</b>\n"+
				"• post_join 拒绝动作: <b>%s</b>\n"+
				"• 难以确定 (灰区): <b>%s</b>\n"+
				"• AI 报错/超时: <b>%s</b>\n\n"+
				"<i>提示：pending 将保持待审并记录数据库，供后续 Mini App / 回退验证流程接管。</i>",
			formatFailAction(cfg.FailAction),
			formatBorderlineAction(cfg.BorderlineAction),
			formatErrorPolicy(cfg.ErrorPolicy),
		)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.FailAction == domain.FailActionKick, "Kick")).WithCallbackData(encodeMenuCB(id, "act", "fk")),
				tu.InlineKeyboardButton(radio(cfg.FailAction == domain.FailActionBan, "Ban")).WithCallbackData(encodeMenuCB(id, "act", "fb")),
				tu.InlineKeyboardButton(radio(cfg.FailAction == domain.FailActionMute, "Mute")).WithCallbackData(encodeMenuCB(id, "act", "fm")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.BorderlineAction == domain.BorderlinePending, "灰区待审")).WithCallbackData(encodeMenuCB(id, "act", "bp")),
				tu.InlineKeyboardButton(radio(cfg.BorderlineAction == domain.BorderlineReject, "灰区拒绝")).WithCallbackData(encodeMenuCB(id, "act", "br")),
				tu.InlineKeyboardButton(radio(cfg.BorderlineAction == domain.BorderlineApprove, "灰区放行")).WithCallbackData(encodeMenuCB(id, "act", "ba")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.ErrorPolicy == domain.ErrorPolicyPending, "异常待审")).WithCallbackData(encodeMenuCB(id, "act", "ep")),
				tu.InlineKeyboardButton(radio(cfg.ErrorPolicy == domain.ErrorPolicyFailOpen, "异常放行")).WithCallbackData(encodeMenuCB(id, "act", "eo")),
				tu.InlineKeyboardButton(radio(cfg.ErrorPolicy == domain.ErrorPolicyFailClosed, "异常拦截")).WithCallbackData(encodeMenuCB(id, "act", "ec")),
			),
			backRow,
		)
		return text, kb

	case "lc":
		cacheCount := 0
		if s.cache != nil {
			cacheCount, _ = s.cache.GroupEntryCount(ctx, id)
		}
		langHint := ""
		if len(cfg.AllowedLanguages) > 0 && !cfg.EnableLanguage {
			langHint = "\n<i>⚠️ 当前「语言匹配」维度已关闭，请前往「评分维度」开启后生效。</i>"
		}
		text := fmt.Sprintf(
			"<b>🌐 语言与缓存设置</b>\n"+
				"• 允许语言（可多选，匹配其一即放行）: %s\n"+
				"• 语言匹配开关: <b>%s</b>%s\n"+
				"• 缓存开关: <b>%s</b>\n"+
				"• 缓存 TTL: <code>%s</code>\n"+
				"• 本群活跃缓存: <b>%d</b> 条\n\n"+
				"<i>其他语种可用命令设置：<code>/setlang zh,en,uk</code> 或 <code>/setlang add nl</code></i>",
			formatLangs(cfg.AllowedLanguages), boolCN(cfg.EnableLanguage), langHint,
			boolCN(cfg.CacheEnabled), formatTTL(cfg.CacheTTLSec), cacheCount,
		)
		rows := make([][]telego.InlineKeyboardButton, 0, 7)
		for i := 0; i < len(domain.CommonLanguages); i += 4 {
			end := i + 4
			if end > len(domain.CommonLanguages) {
				end = len(domain.CommonLanguages)
			}
			row := make([]telego.InlineKeyboardButton, 0, end-i)
			for _, lang := range domain.CommonLanguages[i:end] {
				active := domain.HasAllowedLanguage(cfg.AllowedLanguages, lang.Code)
				row = append(row, tu.InlineKeyboardButton(toggle(active, lang.Label)).WithCallbackData(encodeMenuCB(id, "lc", "t_"+lang.Code)))
			}
			rows = append(rows, row)
		}
		rows = append(rows,
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("🌐 不限语言 (清空)").WithCallbackData(encodeMenuCB(id, "lc", "l_off")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.CacheEnabled, "启用缓存")).WithCallbackData(encodeMenuCB(id, "lc", "ct")),
				tu.InlineKeyboardButton("TTL: "+formatTTL(cfg.CacheTTLSec)+" ↻").WithCallbackData(encodeMenuCB(id, "lc", "ttl")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("🧹 清空本群缓存").WithCallbackData(encodeMenuCB(id, "lc", "clr")),
			),
			backRow,
		)
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	case "prov":
		text := fmt.Sprintf(
			"<b>🧠 选择 AI Provider</b>\n当前生效: <code>%s</code> (<code>%s</code>)\n<i>仅可选择服务端已配置的命名实例，不会暴露任何密钥。</i>",
			html.EscapeString(prov.Name()), html.EscapeString(prov.Model()),
		)
		rows := [][]telego.InlineKeyboardButton{
			tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.ProviderName == "", "全局默认 ("+s.registry.DefaultName()+")")).WithCallbackData(encodeMenuCB(id, "prov", "default"))),
		}
		for _, name := range s.registry.Names() {
			info, _ := s.registry.Info(name)
			label := fmt.Sprintf("%s (%s)", name, info.Type)
			rows = append(rows, tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.ProviderName == name, label)).WithCallbackData(encodeMenuCB(id, "prov", name)),
			))
		}
		rows = append(rows, backRow)
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	default: // home
		text := fmt.Sprintf(
			"<b>⚙️ AI Captcha Bot 配置面板</b>\n"+
				"Chat ID: <code>%d</code>\n"+
				"• 验证模式: <b>%s</b>\n"+
				"• Provider: <code>%s</code> (<code>%s</code>)\n"+
				"• 允许语言: %s\n"+
				"• 缓存: %s (TTL %s)\n"+
				"• 灰区: %s | 异常: %s",
			id,
			formatModeShort(cfg.Mode),
			html.EscapeString(prov.Name()), html.EscapeString(prov.Model()),
			formatLangs(cfg.AllowedLanguages),
			boolCN(cfg.CacheEnabled), formatTTL(cfg.CacheTTLSec),
			formatBorderlineAction(cfg.BorderlineAction),
			formatErrorPolicy(cfg.ErrorPolicy),
		)
		rows := [][]telego.InlineKeyboardButton{
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("🔀 模式切换").WithCallbackData(encodeMenuCB(id, "nav", "mode")),
				tu.InlineKeyboardButton("🎯 阈值预设").WithCallbackData(encodeMenuCB(id, "nav", "thresh")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("🧩 评分维度").WithCallbackData(encodeMenuCB(id, "nav", "dims")),
				tu.InlineKeyboardButton("⚡ 处置策略").WithCallbackData(encodeMenuCB(id, "nav", "act")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("🌐 语言与缓存").WithCallbackData(encodeMenuCB(id, "nav", "lc")),
			),
		}
		if s.cfg.AI.AllowGroupProviderOverride && len(s.registry.Names()) > 1 {
			rows[2] = append(rows[2], tu.InlineKeyboardButton("🧠 Provider").WithCallbackData(encodeMenuCB(id, "nav", "prov")))
		}
		if isGroup && s.botUsername != "" {
			deepLink := fmt.Sprintf("https://t.me/%s?start=cfg_%d", s.botUsername, id)
			rows = append(rows, tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("📩 在私聊中配置").WithURL(deepLink),
			))
		}
		rows = append(rows, tu.InlineKeyboardRow(
			tu.InlineKeyboardButton("✖️ 关闭").WithCallbackData(encodeMenuCB(id, "close", "x")),
		))
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}
	}
}

func radio(active bool, label string) string {
	if active {
		return "🔘 " + label
	}
	return "⚪ " + label
}

func toggle(on bool, label string) string {
	if on {
		return "✅ " + label
	}
	return "▫️ " + label
}
