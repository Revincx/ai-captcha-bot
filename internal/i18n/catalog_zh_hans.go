package i18n

var catalogZhHans = map[Key]string{
	KeyCommonOn:        "开启",
	KeyCommonOff:       "关闭",
	KeyCommonUnlimited: "不限",
	KeyCommonNotSet:    "未设置",
	KeyCommonClosed:    "已关闭",
	KeyCommonBack:      "⬅️ 返回主菜单",
	KeyCommonClose:     "✖️ 关闭",
	KeyCommonInvalidOp: "无效操作",
	KeyCommonReadErr:   "读取群设置失败，请稍后重试。",
	KeyCommonSaveErr:   "保存设置失败，请稍后重试。",
	KeyCommonAuto:      "自动跟随 Telegram",
	KeyCommonAutoFmt:   "自动（%s）",

	KeyDurationDays:    "%d天",
	KeyDurationHours:   "%d小时",
	KeyDurationMinutes: "%d分钟",
	KeyDurationSeconds: "%d秒",

	KeyCacheKeyUserGroup:    "按用户和群组",
	KeyCacheKeyProfileAware: "资料变化后重查",

	KeyRiskSafe:          "安全",
	KeyRiskSuspicious:    "可疑",
	KeyRiskHigh:          "高风险",
	KeyCustomRuleApprove: "优先放行",
	KeyCustomRuleReject:  "优先拒绝",
	KeyCustomRuleNoMatch: "未命中",
	KeyLangOther:         "其他语言",
	KeyLangUnknown:    "未知",

	KeyModeOff:           "关闭",
	KeyModeJoinRequest:   "审批入群申请",
	KeyModePostJoin:      "入群后验证",
	KeyFailKick:          "踢出群组",
	KeyFailBan:           "永久封禁",
	KeyFailMute:          "保持禁言",
	KeyBorderlinePending:           "暂不处理",
	KeyBorderlinePendingWebCaptcha: "网页人机验证",
	KeyBorderlineReject:            "直接拒绝",
	KeyBorderlineApprove:           "直接放行",
	KeyErrorPending:                "暂不处理",
	KeyErrorPendingWebCaptcha:      "网页人机验证",
	KeyErrorFailOpen:               "出错时放行",
	KeyErrorFailClosed:             "出错时拦截",
	KeyVerdictApprove:              "✅ 通过",
	KeyVerdictBorderline:           "🟡 待定",
	KeyVerdictBorderlineWebCaptcha: "🟡 需人机验证",
	KeyVerdictReject:               "🚫 拒绝",

	KeyAuthGroupOnly:          "请在群里使用这个命令，或者在群里发 /settings 后点「私聊设置」。",
	KeyAuthGroupOrConnect:     "请先在私聊中发送 <code>/settings &lt;群组或频道ID&gt;</code>（或 <code>/config &lt;群组或频道ID&gt;</code>）连接到要管理的聊天，或在群里直接使用。",
	KeyAuthAdminOnly:          "⛔ 只有管理员可以使用这个命令。",
	KeyAuthAdminOnlyDM:        "⛔ 你不是这个群组或频道的管理员，无法修改设置。",
	KeyAuthAdminOnlyCB:        "只有管理员可以操作",
	KeyPermHeader:             "⚠️ 权限提醒",
	KeyPermFetchFailed:        "无法查看机器人权限，请确认机器人还在群里。",
	KeyPermFetchFailedChannel: "无法查看机器人权限，请确认机器人还在频道里。",
	KeyPermNotAdmin:           "机器人还不是群管理员，请先将它设为管理员。",
	KeyPermNotAdminChannel:    "机器人还不是频道管理员，请先将它设为管理员。",
	KeyPermNeedInvite:         "使用「审批入群申请」模式时，请给机器人开启「邀请用户」权限。",
	KeyPermNeedInviteChannel:  "审批频道加入申请时，请给机器人开启「邀请用户」权限。",
	KeyPermNeedRestrict:       "使用「入群后验证」模式时，请给机器人开启「封禁/限制用户」权限。",
	KeyPermSuggestDelete:      "建议同时开启「删除消息」权限，方便清理命令提示。",

	KeyChatTypeChannel:       "频道",
	KeyChatTypeGroup:         "群组",
	KeyDMConnectedHint:       "🔗 当前%s: <b>%s</b>（<code>%d</code>）\n\n",
	KeyCmdConnectUsage:       "用法: <code>/settings &lt;群组或频道ID&gt;</code>（例如 <code>-1001234567890</code> 或 <code>@channel</code>）\n断开当前连接: <code>/settings disconnect</code>",
	KeyCmdConnectDMOnly:      "请在与机器人的私聊中使用 <code>/settings &lt;群组或频道ID&gt;</code> 连接其他聊天。",
	KeyCmdConnectNotFound:    "⚠️ 找不到这个群组或频道，请确认机器人已经加入该聊天且 ID 正确。",
	KeyCmdConnectInvalidType: "⚠️ 只能连接群组、超级群组或频道。",
	KeyCmdDisconnected:       "✅ 已断开当前聊天的私聊管理连接。",
	KeyCmdNotConnected:       "ℹ️ 当前没有连接任何群组或频道。",

	KeyCmdStartWelcome: "<b>👋 入群与频道验证机器人</b>\n" +
		"帮你自动审核群组与私密频道的新成员、拦住广告号和恶意机器人。\n\n" +
		"• 把机器人拉进群组或频道并设为管理员\n" +
		"• 群组内直接发送 /settings 打开按钮设置面板\n" +
		"• 管理私密频道（或远程管理群组）：在私聊发送 <code>/settings &lt;chat_id&gt;</code>\n" +
		"• 群组支持「审批入群申请」和「入群后验证」二选一；频道仅支持「审批加入申请」\n" +
		"• 发送 /setlang 可以切换界面语言（默认自动跟随 Telegram）\n" +
		"• 发送 /help 查看所有命令说明",
	KeyCmdHelp: "<b>📖 命令与权限说明</b>\n\n" +
		"<b>管理员命令</b>\n" +
		"/settings 或 /config — 打开设置面板\n" +
		"/mode [off|join_request|post_join] — 查看或切换验证方式\n" +
		"/status — 查看设置、缓存和近 24 小时统计\n" +
		"/check [用户ID] — 试测用户风险评分\n" +
		"/cache [stats|clear [用户ID]] — 查看或清空缓存\n" +
		"/setlang [auto|zh-hans|zh-hant|en] — 设置机器人界面语言\n" +
		"/setrules &lt;规则内容|clear&gt; — 设置自定义审核规则\n\n" +
		"<b>需要的管理员权限</b>\n" +
		"• 审批入群/频道申请：需要「邀请用户」权限\n" +
		"• 群组入群后验证：需要「封禁/限制用户」权限\n" +
		"• 建议开启「删除消息」权限",
	KeyCmdHelpForceCaptcha:        "\n/forcecaptcha [on|off] — 开关强制网页人机验证",
	KeyCmdHelpSetTTL:              "\n/setttl [时长|default] — 设置验证超时时间",
	KeyCmdModeCurrent:             "当前验证方式: <b>%s</b>\n可选: <code>off</code> 关闭 | <code>join_request</code> 审批入群申请 | <code>post_join</code> 入群后验证\n同一时间只能开一种。",
	KeyCmdModeCurrentChannel:      "当前验证方式: <b>%s</b>\n频道可选: <code>off</code> 关闭 | <code>join_request</code> 审批加入申请\n频道不支持入群后验证。",
	KeyCmdModeInvalid:             "参数不对，请填写: <code>off</code>、<code>join_request</code> 或 <code>post_join</code>。",
	KeyCmdModeInvalidChannel:      "参数不对，频道请填写: <code>off</code> 或 <code>join_request</code>。",
	KeyCmdModeChannelNoPJ:         "⚠️ 频道不支持「入群后验证」模式，只能选择 <code>off</code> 或 <code>join_request</code>。",
	KeyCmdModeSwitchFail:          "切换失败，请稍后重试。",
	KeyCmdModeSwitched:            "✅ 已将验证方式改为: <b>%s</b>\n",
	KeyCmdForceCaptchaUnavailable: "当前未启用网页人机验证，无法开启强制人机验证。",
	KeyCmdForceCaptchaCurrent:     "当前强制人机验证: <b>%s</b>\n用法: <code>/forcecaptcha on</code> 开启 | <code>/forcecaptcha off</code> 关闭\n开启后将跳过智能审核，所有入群均直接使用网页人机验证。",
	KeyCmdForceCaptchaInvalid:     "参数不对，请填写: <code>on</code> 或 <code>off</code>。",
	KeyCmdForceCaptchaUpdated:     "✅ 已将本群强制人机验证设为: <b>%s</b>",
	KeyCmdSetTTLUnavailable:       "当前未启用网页人机验证，无法设置验证超时时间。",
	KeyCmdSetTTLInvalid:           "时长格式不对。\n用法: <code>/setttl 30s</code> | <code>/setttl 2min</code> | <code>/setttl 5m</code> | <code>/setttl 1h</code> | <code>/setttl default</code>",
	KeyCmdSetTTLRange:             "验证超时时间需要在 <b>%s</b> 到 <b>%s</b> 之间。",
	KeyCmdSetTTLUpdated:           "✅ 已将验证超时时间设为: <b>%s</b>",
	KeyCmdSetTTLReset:             "✅ 已恢复为默认验证超时时间: <b>%s</b>",
	KeyCmdCheckUsage:      "用法: 回复某人的消息发送 /check，或发送 <code>/check &lt;用户ID&gt;</code>。",
	KeyCmdCheckNotFound:   "⚠️ 找不到这个用户，可能机器人还没见过他，或者用户 ID 不存在。",
	KeyCmdCheckNotUser:    "⚠️ 只能检查普通用户，不支持检查机器人、频道或群组。",
	KeyCmdCheckFailed:     "⚠️ 检查失败，请稍后再试。",
	KeyCmdCheckAIDisabled: "ℹ️ 当前未开启智能评分，所有验证均直接使用人机验证，无法试测评分结果。",
	KeyCmdCacheStats: "<b>🗄️ 缓存状态</b>\n开关: %s | 缓存时长: %s | 匹配方式: %s\n本群当前缓存: <b>%d</b> 条\n\n" +
		"清理命令:\n<code>/cache clear</code> — 清空本群缓存\n<code>/cache clear &lt;用户ID&gt;</code> — 清空指定用户缓存",
	KeyCmdCacheDisabled:   "缓存当前未开启。",
	KeyCmdCacheBadUserID:  "用户ID格式不对。",
	KeyCmdCacheClearFail:  "清空缓存失败，请稍后重试。",
	KeyCmdCacheClearedUsr: "✅ 已清空用户 <code>%d</code> 的缓存（共 %d 条）。",
	KeyCmdCacheClearedGrp: "✅ 已清空本群缓存（共 %d 条）。",
	KeyCmdCacheUsage:      "用法: <code>/cache stats</code> | <code>/cache clear [用户ID]</code>",
	KeyCmdSetLangInvalid:  "不支持这个语言参数。\n用法: <code>/setlang auto</code> | <code>zh-hans</code> | <code>zh-hant</code> | <code>en</code>",
	KeyCmdSetLangUpdated:  "✅ 界面语言已改为: <b>%s</b>",
	KeyCmdSetRulesCur:    "当前自定义规则: <i>%s</i>\n用法: <code>/setrules 规则内容</code> 或 <code>/setrules clear</code>",
	KeyCmdSetRulesTooLng: "规则内容请控制在 600 字以内。",
	KeyCmdSetRulesClr:    "✅ 已清除本群自定义规则。",
	KeyCmdSetRulesSet:    "✅ 已更新本群自定义规则:\n<i>%s</i>",

	KeyReportEvalTitle:    "<b>🔍 入群检查报告</b>\n",
	KeyReportEvalUser:     "用户: <b>%s</b>（<code>%d</code>）\n",
	KeyReportEvalUsername: "用户名: @%s\n",
	KeyReportEvalBio:          "简介: <i>%s</i>\n",
	KeyReportEvalPersonalChat: "个人频道: %s\n",
	KeyReportEvalAudios:       "资料音乐: %d 首\n",
	KeyReportEvalGifts:        "资料礼物: %d 个\n",
	KeyReportEvalAvatar:       "头像数量: %d",
	KeyReportEvalAvatarIn: "，已分析头像",
	KeyReportEvalVerdict:  "结论: <b>%s</b>\n",
	KeyReportEvalComp:     "综合风险: <code>%s</code> <b>%.2f</b>\n\n",
	KeyReportEvalCustomR:  "• 自定义规则: <b>%s</b>（可信度 %.2f）\n",
	KeyReportEvalSpam:     "• 广告/骚扰风险: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalBot:      "• 机器人/采集风险: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalLangMat:  "• 语言匹配度: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalLangDet:  "• 识别出的语言: %s（可信度 %.2f）\n",
	KeyReportEvalAuth:     "• 资料可信度: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalAvatarR:  "• 头像异常风险: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalOverall:  "• 综合判断: <b>%s</b>（可信度 %.2f）\n",
	KeyReportEvalReasons:  "\n判断原因:\n",
	KeyReportEvalLive:     "实时检查",
	KeyReportEvalCached:   "命中缓存",
	KeyReportEvalMeta:     "\n来源: %s | 耗时: %d 毫秒",

	KeyReportStatusTitle:        "<b>📊 本群验证状态</b>\n",
	KeyReportStatusTitleChannel: "<b>📊 频道验证状态</b>\n",
	KeyReportStatusTitleLine:    "名称: <b>%s</b>\n",
	KeyReportStatusChatID:       "群组编号: <code>%d</code>\n",
	KeyReportStatusChannelID:    "频道编号: <code>%d</code>\n",
	KeyReportStatusMode:         "验证方式: <b>%s</b>\n",
	KeyReportStatusForceCaptcha: "强制人机验证: <b>%s</b>\n",
	KeyReportStatusChallengeTTL: "验证超时时间: <b>%s</b>\n",
	KeyReportStatusRateLimit:    "限流保护: <b>%s</b>\n",
	KeyReportStatusBotLn:        "机器人界面语言: <b>%s</b>\n",
	KeyReportStatusUsrLn:  "允许的用户语言: %s\n",
	KeyReportStatusCache:          "缓存: %s（时长 %s，当前 %d 条）\n",
	KeyReportStatusPend:           "待处理记录: %d 条\n",
	KeyReportStatusPendWebCaptcha: "进行中的人机验证: %d 条\n",
	KeyReportStatusPolicy:         "拿不准时: %s | 出错时: %s\n",
	KeyReportStatusFailA:  "验证未通过时: %s\n",
	KeyReportStatusThresh: "拦截标准: 广告 %.2f | 机器人 %.2f | 语言不符 %.2f | 综合 %.2f | 待定 %.2f\n",
	KeyReportStatusRules:  "自定义规则: <i>%s</i>\n",
	KeyReportStatus24h:    "\n<b>近 24 小时统计</b>\n",
	KeyReportStatusTotal:  "共处理 %d 次 | ✅ 通过 %d | 🚫 拒绝 %d | 🟡 待定 %d | ⚠️ 出错 %d\n",
	KeyReportStatusHit:    "缓存命中率: %.1f%%（%d/%d）\n",

	KeyMenuHomeText: "<b>⚙️ 入群验证设置</b>\n" +
		"群组编号: <code>%d</code>\n" +
		"• 验证方式: <b>%s</b>\n" +
		"• 界面语言: <b>%s</b>\n" +
		"• 允许的用户语言: %s\n" +
		"• 缓存: %s（时长 %s）\n" +
		"• 拿不准时: %s | 出错时: %s",
	KeyMenuHomeTextChannel: "<b>⚙️ 频道审批设置</b>\n" +
		"频道编号: <code>%d</code>\n" +
		"• 验证方式: <b>%s</b>\n" +
		"• 界面语言: <b>%s</b>\n" +
		"• 允许的用户语言: %s\n" +
		"• 缓存: %s（时长 %s）\n" +
		"• 拿不准时: %s | 出错时: %s",
	KeyMenuHomeTitleLine:        "名称: <b>%s</b>\n",
	KeyMenuHomeDMHint:           "\n<i>已连接到私聊管理：后续命令将直接作用于此聊天。</i>",
	KeyMenuHomeForceCaptchaLine: "\n• 强制人机验证: <b>%s</b>",
	KeyMenuHomeChallengeTTLLine: "\n• 验证超时: <b>%s</b>",
	KeyMenuHomeRateLimitLine:    "\n• 限流保护: <b>%s</b>",
	KeyMenuBtnMode:              "🔀 验证方式",
	KeyMenuBtnThresh:            "🎯 严格程度",
	KeyMenuBtnDims:              "🧩 检查项目",
	KeyMenuBtnAct:               "⚡ 处理方式",
	KeyMenuBtnLang:              "🌐 允许的语言",
	KeyMenuBtnCache:             "🗄️ 缓存设置",
	KeyMenuBtnChallengeTTL:      "⏱️ 验证超时: %s",
	KeyMenuBtnRateLimit:         "🛡️ 限流保护: %s",
	KeyMenuBtnBotLang:           "🗣️ 界面语言",
	KeyMenuBtnDM:                "📩 私聊设置",
	KeyMenuBtnDisconnect:        "🔌 断开连接",

	KeyMenuModeText:            "<b>🔀 选择验证方式</b>\n同一个群只能选其中一种方式：\n\n当前方式: <b>%s</b>\n",
	KeyMenuModeTextChannel:     "<b>🔀 选择频道验证方式</b>\n频道仅支持审批加入申请或关闭验证：\n\n当前方式: <b>%s</b>\n",
	KeyMenuModeForceCaptchaLn:  "强制人机验证: <b>%s</b>（开启后跳过智能审核，全部使用网页人机验证）\n",
	KeyMenuModeBtnOff:          "关闭",
	KeyMenuModeBtnJR:           "审批入群申请",
	KeyMenuModeBtnPJ:           "入群后验证",
	KeyMenuModeBtnForceCaptcha: "强制人机验证",
	KeyMenuThreshText:     "<b>🎯 严格程度与拦截标准</b>\n分数越高越容易放行，分数越低越严格：\n\n• 广告/骚扰拦截线: <code>%.2f</code>\n• 机器人/采集拦截线: <code>%.2f</code>\n• 综合风险拦截线: <code>%.2f</code>\n• 拿不准待定线: <code>%.2f</code>\n• 语言不符拦截线: <code>%.2f</code>",
	KeyMenuPresetRelaxed:  "宽松",
	KeyMenuPresetBalanced: "标准",
	KeyMenuPresetStrict:   "严格",
	KeyMenuBtnSpamMinus:   "广告 -",
	KeyMenuBtnSpamPlus:    "广告 +",
	KeyMenuBtnBotMinus:    "机器人 -",
	KeyMenuBtnBotPlus:     "机器人 +",
	KeyMenuBtnCompMinus:   "综合 -",
	KeyMenuBtnCompPlus:    "综合 +",
	KeyMenuBtnBorderMinus: "待定 -",
	KeyMenuBtnBorderPlus:  "待定 +",
	KeyMenuBtnLangMinus:   "语言不符 -",
	KeyMenuBtnLangPlus:    "语言不符 +",

	KeyMenuDimsText:  "<b>🧩 检查项目开关</b>\n点一下就能开启或关闭对应检查：",
	KeyMenuDimSpam:   "广告/骚扰识别",
	KeyMenuDimBot:    "机器人/采集识别",
	KeyMenuDimLang:   "语言匹配",
	KeyMenuDimAuth:   "资料可信度",
	KeyMenuDimAvatar: "头像图片检查",
	KeyMenuActText: "<b>⚡ 处理方式</b>\n" +
		"• 入群后验证未通过时: <b>%s</b>\n" +
		"• 拿不准时: <b>%s</b>\n" +
		"• 检查出错或超时时: <b>%s</b>\n\n" +
		"<i>%s</i>",
	KeyMenuActTextChannel: "<b>⚡ 处理方式</b>\n" +
		"• 拿不准时: <b>%s</b>\n" +
		"• 检查出错或超时时: <b>%s</b>\n\n" +
		"<i>%s</i>",
	KeyMenuActNotePending:     "说明：选择「暂不处理」会先保留待审并记录下来，如需二次验证可在配置中开启网页人机验证。",
	KeyMenuActNoteWebCaptcha:  "说明：选择「网页人机验证」会引导用户完成人机验证，验证通过后自动放行。",
	KeyMenuActFailKick:        "踢出",
	KeyMenuActFailBan:         "封禁",
	KeyMenuActFailMute:        "禁言",
	KeyMenuActBPend:           "拿不准: 暂不处理",
	KeyMenuActBPendWebCaptcha: "拿不准: 人机验证",
	KeyMenuActBRej:            "拿不准: 拒绝",
	KeyMenuActBApp:            "拿不准: 放行",
	KeyMenuActEPend:           "出错时: 暂不处理",
	KeyMenuActEPendWebCaptcha: "出错时: 人机验证",
	KeyMenuActEOpen:           "出错时: 放行",
	KeyMenuActEClose:          "出错时: 拦截",
	KeyMenuLangText: "<b>🌐 允许的用户语言</b>\n" +
		"• 允许的用户语言（可多选，符合任意一种就通过）: %s\n" +
		"• 语言匹配开关: <b>%s</b>%s",
	KeyMenuLangOffHint: "\n<i>⚠️ 「语言匹配」检查现在是关着的，去「检查项目」里打开后才会生效。</i>",
	KeyMenuCacheText: "<b>🗄️ 缓存设置</b>\n" +
		"• 缓存开关: <b>%s</b>\n" +
		"• 缓存时长: <code>%s</code>\n" +
		"• 本群当前缓存: <b>%d</b> 条",
	KeyMenuBtnLangClr:  "🌐 不限语言（清空）",
	KeyMenuBtnCacheOn:  "启用缓存",
	KeyMenuBtnCacheTTL: "缓存时长: %s ↻",
	KeyMenuBtnCacheClr: "🧹 清空本群缓存",
	KeyMenuTTLText: "<b>⏱️ 验证超时时间</b>\n" +
		"• 当前设置: <b>%s</b>\n\n" +
		"用户需在此时长内完成人机验证，超时后将自动按策略处理。\n" +
		"点击下方按钮快捷选择，或发送命令自定义任意时长（范围 %s ～ %s）：\n" +
		"<code>/setttl 30s</code> | <code>/setttl 2min</code> | <code>/setttl default</code>",
	KeyMenuBtnTTLReset: "↩️ 恢复默认（%s）",
	KeyMenuRLText: "<b>🛡️ 限流保护</b>\n" +
		"• 当前状态: <b>%s</b>%s\n\n" +
		"开启后将限制同一用户短时间内反复申请或进出，超限自动临时封禁一段时间。",
	KeyMenuRLGlobalOffHint: "\n<i>⚠️ 全局配置已关闭限流保护，开启后才会生效。</i>",
	KeyMenuRLBtnOn:         "开启",
	KeyMenuRLBtnOff:        "关闭",
	KeyMenuBLangText: "<b>🗣️ 选择机器人界面语言</b>\n" +
		"当前设置: <b>%s</b>\n\n" +
		"选「自动跟随 Telegram」时，会按操作者自己的 Telegram 客户端语言显示（简体中文 / 繁體中文 / English）。",
	KeyMenuSLangText: "<b>🗣️ 设置机器人界面语言</b>\n" +
		"当前设置: <b>%s</b>\n\n" +
		"也可以直接发送命令: <code>/setlang auto|zh-hans|zh-hant|en</code>",
	KeyMenuBLangAuto: "自动跟随 Telegram",

	KeyToastModeOff:           "已关闭验证",
	KeyToastModeJR:            "已改为审批入群申请",
	KeyToastModePJ:            "已改为入群后验证",
	KeyToastChannelNoPostJoin: "频道不支持入群后验证",
	KeyToastDisconnected:      "已断开连接",
	KeyToastForceCaptchaOn:  "已开启强制人机验证",
	KeyToastForceCaptchaOff: "已关闭强制人机验证",
	KeyToastPresetRelaxed: "已切换为宽松",
	KeyToastPresetBal:     "已切换为标准",
	KeyToastPresetStrict:  "已切换为严格",
	KeyToastThreshSpam:    "广告拦截线 %.2f",
	KeyToastThreshBot:     "机器人拦截线 %.2f",
	KeyToastThreshComp:    "综合拦截线 %.2f",
	KeyToastThreshBorder:  "待定线 %.2f",
	KeyToastThreshLang:    "语言不符拦截线 %.2f",
	KeyToastDimSpam:       "已切换广告/骚扰识别",
	KeyToastDimBot:        "已切换机器人/采集识别",
	KeyToastDimLang:       "已切换语言匹配",
	KeyToastDimAuth:       "已切换资料可信度",
	KeyToastDimAvatar:     "已切换头像图片检查",
	KeyToastFailAction:    "未通过时: %s",
	KeyToastBorderline:    "拿不准时: %s",
	KeyToastErrorPolicy:   "出错时: %s",
	KeyToastLangAdded:     "已添加语言: %s",
	KeyToastLangRemoved:   "已移除语言: %s",
	KeyToastLangInvalid:   "语言无效",
	KeyToastLangUnlimited: "已设为不限语言",
	KeyToastCacheToggled:  "已切换缓存开关",
	KeyToastCacheTTL:      "缓存时长: %s",
	KeyToastCacheCleared:  "已清空 %d 条缓存",
	KeyToastCacheDisabled:     "缓存未开启",
	KeyToastChallengeTTL:      "验证超时: %s",
	KeyToastChallengeTTLReset: "已恢复默认超时: %s",
	KeyToastRateLimitOn:       "已开启限流保护",
	KeyToastRateLimitOff:      "已关闭限流保护",
	KeyToastBotLangSet:        "界面语言: %s",

	KeyPostJoinVerifying:           "⏳ %s，欢迎入群！正在验证你的账号信息，验证期间暂时无法发言，请稍候…",
	KeyPostJoinPendingNotice:       "⏳ %s，当前暂时无法自动完成入群验证，验证期间暂时无法发言。请等待群管理员点击下方按钮处理。",
	KeyPostJoinBtnAdminApprove:     "✅ 通过",
	KeyPostJoinBtnAdminReject:      "🚫 拒绝",
	KeyPostJoinToastApproved:       "✅ 已通过该成员的入群验证",
	KeyPostJoinToastRejected:       "🚫 已拒绝并处理该成员",
	KeyPostJoinToastAlreadyHandled: "ℹ️ 该验证已被处理或已失效",
	KeyPostJoinToastUserLeft:       "ℹ️ 该用户已不在群组中",
	KeyPostJoinToastActionFailed:   "⚠️ 操作失败，请检查机器人管理员权限",
	KeyFallbackDMJoinPrompt:        "<b>🛡 入群人机验证</b>\n你正在申请加入群组 <b>%s</b>。\n\n为了确认你是真人用户，请在 <b>%s</b> 内点击下方按钮完成验证。超时未验证将自动拒绝本次申请。",
	KeyFallbackDMJoinPromptChannel: "<b>🛡 频道人机验证</b>\n你正在申请加入频道 <b>%s</b>。\n\n为了确认你是真人用户，请在 <b>%s</b> 内点击下方按钮完成验证。超时未验证将自动拒绝本次申请。",
	KeyFallbackGroupPostJoinPrompt: "👋 %s，欢迎入群！\n请在 <b>%s</b> 内点击下方按钮完成人机验证，通过后即可正常发言。超时未完成将会被移出群组。",
	KeyFallbackBtnVerify:           "🛡 完成人机验证",
	KeyFallbackDMApproved:          "✅ 你已通过群组 <b>%s</b> 的人机验证，欢迎加入！",
	KeyFallbackDMApprovedChannel:   "✅ 你已通过频道 <b>%s</b> 的人机验证，欢迎加入！",
	KeyFallbackDMExpired:           "⌛ 群组 <b>%s</b> 的验证链接已过期，请重新申请入群。",
	KeyFallbackDMExpiredChannel:    "⌛ 频道 <b>%s</b> 的验证链接已过期，请重新申请加入频道。",
	KeyFallbackDMRejected:          "🚫 群组 <b>%s</b> 的入群申请未通过。",
	KeyFallbackDMRejectedChannel:   "🚫 你加入频道 <b>%s</b> 的申请未通过。",
	KeyFallbackDMClosed:            "ℹ️ 群组 <b>%s</b> 的入群申请已被管理员处理或已失效，本次验证已结束。",
	KeyFallbackDMClosedChannel:     "ℹ️ 你加入频道 <b>%s</b> 的申请已被管理员处理或已失效，本次验证已结束。",
}
