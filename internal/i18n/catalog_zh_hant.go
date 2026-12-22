package i18n

var catalogZhHant = map[Key]string{
	KeyCommonOn:        "開啟",
	KeyCommonOff:       "關閉",
	KeyCommonUnlimited: "不限",
	KeyCommonNotSet:    "未設定",
	KeyCommonClosed:    "已關閉",
	KeyCommonBack:      "⬅️ 返回主選單",
	KeyCommonClose:     "✖️ 關閉",
	KeyCommonInvalidOp: "無效操作",
	KeyCommonReadErr:   "讀取群組設定失敗，請稍後再試。",
	KeyCommonSaveErr:   "儲存設定失敗，請稍後再試。",
	KeyCommonAuto:      "自動跟隨 Telegram",
	KeyCommonAutoFmt:   "自動（%s）",

	KeyDurationDays:    "%d天",
	KeyDurationHours:   "%d小時",
	KeyDurationMinutes: "%d分鐘",
	KeyDurationSeconds: "%d秒",

	KeyCacheKeyUserGroup:    "按使用者和群組",
	KeyCacheKeyProfileAware: "資料變更後重查",

	KeyRiskSafe:          "安全",
	KeyRiskSuspicious:    "可疑",
	KeyRiskHigh:          "高風險",
	KeyCustomRuleApprove: "優先放行",
	KeyCustomRuleReject:  "優先拒絕",
	KeyCustomRuleNoMatch: "未命中",
	KeyLangOther:         "其他語言",
	KeyLangUnknown:    "未知",

	KeyModeOff:           "關閉",
	KeyModeJoinRequest:   "審批入群申請",
	KeyModePostJoin:      "入群後驗證",
	KeyFailKick:          "踢出群組",
	KeyFailBan:           "永久封鎖",
	KeyFailMute:          "保持禁言",
	KeyBorderlinePending:           "暫不處理",
	KeyBorderlinePendingWebCaptcha: "網頁人機驗證",
	KeyBorderlineReject:            "直接拒絕",
	KeyBorderlineApprove:           "直接放行",
	KeyErrorPending:                "暫不處理",
	KeyErrorPendingWebCaptcha:      "網頁人機驗證",
	KeyErrorFailOpen:               "出錯時放行",
	KeyErrorFailClosed:             "出錯時攔截",
	KeyVerdictApprove:              "✅ 通過",
	KeyVerdictBorderline:           "🟡 待定",
	KeyVerdictBorderlineWebCaptcha: "🟡 需人機驗證",
	KeyVerdictReject:               "🚫 拒絕",

	KeyAuthGroupOnly:          "請在群組裡使用這個指令，或在群組裡發 /settings 後點「私聊設定」。",
	KeyAuthGroupOrConnect:     "請先在私聊中傳送 <code>/settings &lt;群組或頻道ID&gt;</code>（或 <code>/config &lt;群組或頻道ID&gt;</code>）連線到要管理的對話，或在群組裡直接使用。",
	KeyAuthAdminOnly:          "⛔ 只有管理員可以使用這個指令。",
	KeyAuthAdminOnlyDM:        "⛔ 你不是這個群組或頻道的管理員，無法修改設定。",
	KeyAuthAdminOnlyCB:        "只有管理員可以操作",
	KeyPermHeader:             "⚠️ 權限提醒",
	KeyPermFetchFailed:        "無法查看機器人權限，請確認機器人還在群組裡。",
	KeyPermFetchFailedChannel: "無法查看機器人權限，請確認機器人還在頻道裡。",
	KeyPermNotAdmin:           "機器人還不是群組管理員，請先將它設為管理員。",
	KeyPermNotAdminChannel:    "機器人還不是頻道管理員，請先將它設為管理員。",
	KeyPermNeedInvite:         "使用「審批入群申請」模式時，請給機器人開啟「邀請使用者」權限。",
	KeyPermNeedInviteChannel:  "審批頻道加入申請時，請給機器人開啟「邀請使用者」權限。",
	KeyPermNeedRestrict:       "使用「入群後驗證」模式時，請給機器人開啟「封鎖/限制使用者」權限。",
	KeyPermSuggestDelete:      "建議同時開啟「刪除訊息」權限，方便清理指令提示。",

	KeyChatTypeChannel:       "頻道",
	KeyChatTypeGroup:         "群組",
	KeyDMConnectedHint:       "🔗 目前%s: <b>%s</b>（<code>%d</code>）\n\n",
	KeyCmdConnectUsage:       "用法: <code>/settings &lt;群組或頻道ID&gt;</code>（例如 <code>-1001234567890</code> 或 <code>@channel</code>）\n中斷目前連線: <code>/settings disconnect</code>",
	KeyCmdConnectDMOnly:      "請在與機器人的私聊中使用 <code>/settings &lt;群組或頻道ID&gt;</code> 連線其他對話。",
	KeyCmdConnectNotFound:    "⚠️ 找不到這個群組或頻道，請確認機器人已經加入該對話且 ID 正確。",
	KeyCmdConnectInvalidType: "⚠️ 只能連線群組、超級群組或頻道。",
	KeyCmdDisconnected:       "✅ 已中斷目前對話的私聊管理連線。",
	KeyCmdNotConnected:       "ℹ️ 目前沒有連線任何群組或頻道。",

	KeyCmdStartWelcome: "<b>👋 入群與頻道驗證機器人</b>\n" +
		"幫你自動審核群組與私密頻道的新成員、攔住廣告帳號和惡意機器人。\n\n" +
		"• 把機器人拉進群組或頻道並設為管理員\n" +
		"• 群組內直接傳送 /settings 開啟按鈕設定面板\n" +
		"• 管理私密頻道（或遠端管理群組）：在私聊傳送 <code>/settings &lt;chat_id&gt;</code>\n" +
		"• 群組支援「審批入群申請」和「入群後驗證」二選一；頻道僅支援「審批加入申請」\n" +
		"• 傳送 /setlang 可以切換介面語言（預設自動跟隨 Telegram）\n" +
		"• 傳送 /help 查看所有指令說明",
	KeyCmdHelp: "<b>📖 指令與權限說明</b>\n\n" +
		"<b>管理員指令</b>\n" +
		"/settings 或 /config — 開啟設定面板\n" +
		"/mode [off|join_request|post_join] — 查看或切換驗證方式\n" +
		"/status — 查看設定、快取和近 24 小時統計\n" +
		"/check [使用者ID] — 試測使用者風險評分\n" +
		"/cache [stats|clear [使用者ID]] — 查看或清空快取\n" +
		"/setlang [auto|zh-hans|zh-hant|en] — 設定機器人介面語言\n" +
		"/setrules &lt;規則內容|clear&gt; — 設定自訂審核規則\n\n" +
		"<b>需要的管理員權限</b>\n" +
		"• 審批入群/頻道申請：需要「邀請使用者」權限\n" +
		"• 群組入群後驗證：需要「封鎖/限制使用者」權限\n" +
		"• 建議開啟「刪除訊息」權限",
	KeyCmdHelpForceCaptcha:        "\n/forcecaptcha [on|off] — 開關強制網頁人機驗證",
	KeyCmdHelpSetTTL:              "\n/setttl [時長|default] — 設定驗證逾時時間",
	KeyCmdModeCurrent:             "目前驗證方式: <b>%s</b>\n可選: <code>off</code> 關閉 | <code>join_request</code> 審批入群申請 | <code>post_join</code> 入群後驗證\n同一時間只能開一種。",
	KeyCmdModeCurrentChannel:      "目前驗證方式: <b>%s</b>\n頻道可選: <code>off</code> 關閉 | <code>join_request</code> 審批加入申請\n頻道不支援入群後驗證。",
	KeyCmdModeInvalid:             "參數不對，請填寫: <code>off</code>、<code>join_request</code> 或 <code>post_join</code>。",
	KeyCmdModeInvalidChannel:      "參數不對，頻道請填寫: <code>off</code> 或 <code>join_request</code>。",
	KeyCmdModeChannelNoPJ:         "⚠️ 頻道不支援「入群後驗證」模式，只能選擇 <code>off</code> 或 <code>join_request</code>。",
	KeyCmdModeSwitchFail:          "切換失敗，請稍後再試。",
	KeyCmdModeSwitched:            "✅ 已將驗證方式改為: <b>%s</b>\n",
	KeyCmdForceCaptchaUnavailable: "目前未啟用網頁人機驗證，無法開啟強制人機驗證。",
	KeyCmdForceCaptchaCurrent:     "目前強制人機驗證: <b>%s</b>\n用法: <code>/forcecaptcha on</code> 開啟 | <code>/forcecaptcha off</code> 關閉\n開啟後將跳過智慧審核，所有入群均直接使用網頁人機驗證。",
	KeyCmdForceCaptchaInvalid:     "參數不對，請填寫: <code>on</code> 或 <code>off</code>。",
	KeyCmdForceCaptchaUpdated:     "✅ 已將本群強制人機驗證設為: <b>%s</b>",
	KeyCmdSetTTLUnavailable:       "目前未啟用網頁人機驗證，無法設定驗證逾時時間。",
	KeyCmdSetTTLInvalid:           "時長格式不對。\n用法: <code>/setttl 30s</code> | <code>/setttl 2min</code> | <code>/setttl 5m</code> | <code>/setttl 1h</code> | <code>/setttl default</code>",
	KeyCmdSetTTLRange:             "驗證逾時時間需要在 <b>%s</b> 到 <b>%s</b> 之間。",
	KeyCmdSetTTLUpdated:           "✅ 已將驗證逾時時間設為: <b>%s</b>",
	KeyCmdSetTTLReset:             "✅ 已恢復為預設驗證逾時時間: <b>%s</b>",
	KeyCmdCheckUsage:      "用法: 回覆某人的訊息傳送 /check，或傳送 <code>/check &lt;使用者ID&gt;</code>。",
	KeyCmdCheckNotFound:   "⚠️ 找不到這個使用者，可能機器人還沒見過他，或使用者 ID 不存在。",
	KeyCmdCheckNotUser:    "⚠️ 只能檢查普通使用者，不支援檢查機器人、頻道或群組。",
	KeyCmdCheckFailed:     "⚠️ 檢查失敗，請稍後再試。",
	KeyCmdCheckAIDisabled: "ℹ️ 目前未開啟智慧評分，所有驗證均直接使用人機驗證，無法試測評分結果。",
	KeyCmdCacheStats: "<b>🗄️ 快取狀態</b>\n開關: %s | 快取時長: %s | 比對方式: %s\n本群目前快取: <b>%d</b> 筆\n\n" +
		"清理指令:\n<code>/cache clear</code> — 清空本群快取\n<code>/cache clear &lt;使用者ID&gt;</code> — 清空指定使用者快取",
	KeyCmdCacheDisabled:   "快取目前未開啟。",
	KeyCmdCacheBadUserID:  "使用者ID格式不對。",
	KeyCmdCacheClearFail:  "清空快取失敗，請稍後再試。",
	KeyCmdCacheClearedUsr: "✅ 已清空使用者 <code>%d</code> 的快取（共 %d 筆）。",
	KeyCmdCacheClearedGrp: "✅ 已清空本群快取（共 %d 筆）。",
	KeyCmdCacheUsage:      "用法: <code>/cache stats</code> | <code>/cache clear [使用者ID]</code>",
	KeyCmdSetLangInvalid:  "不支援這個語言參數。\n用法: <code>/setlang auto</code> | <code>zh-hans</code> | <code>zh-hant</code> | <code>en</code>",
	KeyCmdSetLangUpdated:  "✅ 介面語言已改為: <b>%s</b>",
	KeyCmdSetRulesCur:    "目前自訂規則: <i>%s</i>\n用法: <code>/setrules 規則內容</code> 或 <code>/setrules clear</code>",
	KeyCmdSetRulesTooLng: "規則內容請控制在 600 字以內。",
	KeyCmdSetRulesClr:    "✅ 已清除本群自訂規則。",
	KeyCmdSetRulesSet:    "✅ 已更新本群自訂規則:\n<i>%s</i>",

	KeyReportEvalTitle:    "<b>🔍 入群檢查報告</b>\n",
	KeyReportEvalUser:     "使用者: <b>%s</b>（<code>%d</code>）\n",
	KeyReportEvalUsername: "使用者名稱: @%s\n",
	KeyReportEvalBio:          "簡介: <i>%s</i>\n",
	KeyReportEvalPersonalChat: "個人頻道: %s\n",
	KeyReportEvalAudios:       "個人音樂: %d 首\n",
	KeyReportEvalGifts:        "個人禮物: %d 個\n",
	KeyReportEvalAvatar:       "頭像數量: %d",
	KeyReportEvalAvatarIn: "，已分析頭像",
	KeyReportEvalVerdict:  "結論: <b>%s</b>\n",
	KeyReportEvalComp:     "綜合風險: <code>%s</code> <b>%.2f</b>\n\n",
	KeyReportEvalCustomR:  "• 自訂規則: <b>%s</b>（可信度 %.2f）\n",
	KeyReportEvalSpam:     "• 廣告/騷擾風險: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalBot:      "• 機器人/採集風險: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalLangMat:  "• 語言符合度: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalLangDet:  "• 識別出的語言: %s（可信度 %.2f）\n",
	KeyReportEvalAuth:     "• 資料可信度: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalAvatarR:  "• 頭像異常風險: <code>%s</code> %.2f（可信度 %.2f）\n",
	KeyReportEvalOverall:  "• 綜合判斷: <b>%s</b>（可信度 %.2f）\n",
	KeyReportEvalReasons:  "\n判斷原因:\n",
	KeyReportEvalLive:     "即時檢查",
	KeyReportEvalCached:   "命中快取",
	KeyReportEvalMeta:     "\n來源: %s | 耗時: %d 毫秒",

	KeyReportStatusTitle:        "<b>📊 本群驗證狀態</b>\n",
	KeyReportStatusTitleChannel: "<b>📊 頻道驗證狀態</b>\n",
	KeyReportStatusTitleLine:    "名稱: <b>%s</b>\n",
	KeyReportStatusChatID:       "群組編號: <code>%d</code>\n",
	KeyReportStatusChannelID:    "頻道編號: <code>%d</code>\n",
	KeyReportStatusMode:         "驗證方式: <b>%s</b>\n",
	KeyReportStatusForceCaptcha: "強制人機驗證: <b>%s</b>\n",
	KeyReportStatusChallengeTTL: "驗證逾時時間: <b>%s</b>\n",
	KeyReportStatusRateLimit:    "限流保護: <b>%s</b>\n",
	KeyReportStatusBotLn:        "機器人介面語言: <b>%s</b>\n",
	KeyReportStatusUsrLn:  "允許的使用者語言: %s\n",
	KeyReportStatusCache:          "快取: %s（時長 %s，目前 %d 筆）\n",
	KeyReportStatusPend:           "待處理紀錄: %d 筆\n",
	KeyReportStatusPendWebCaptcha: "進行中的人機驗證: %d 筆\n",
	KeyReportStatusPolicy:         "拿不準時: %s | 出錯時: %s\n",
	KeyReportStatusFailA:  "驗證未通過時: %s\n",
	KeyReportStatusThresh: "攔截標準: 廣告 %.2f | 機器人 %.2f | 語言不符 %.2f | 綜合 %.2f | 待定 %.2f\n",
	KeyReportStatusRules:  "自訂規則: <i>%s</i>\n",
	KeyReportStatus24h:    "\n<b>近 24 小時統計</b>\n",
	KeyReportStatusTotal:  "共處理 %d 次 | ✅ 通過 %d | 🚫 拒絕 %d | 🟡 待定 %d | ⚠️ 出錯 %d\n",
	KeyReportStatusHit:    "快取命中率: %.1f%%（%d/%d）\n",

	KeyMenuHomeText: "<b>⚙️ 入群驗證設定</b>\n" +
		"群組編號: <code>%d</code>\n" +
		"• 驗證方式: <b>%s</b>\n" +
		"• 介面語言: <b>%s</b>\n" +
		"• 允許的使用者語言: %s\n" +
		"• 快取: %s（時長 %s）\n" +
		"• 拿不準時: %s | 出錯時: %s",
	KeyMenuHomeTextChannel: "<b>⚙️ 頻道審批設定</b>\n" +
		"頻道編號: <code>%d</code>\n" +
		"• 驗證方式: <b>%s</b>\n" +
		"• 介面語言: <b>%s</b>\n" +
		"• 允許的使用者語言: %s\n" +
		"• 快取: %s（時長 %s）\n" +
		"• 拿不準時: %s | 出錯時: %s",
	KeyMenuHomeTitleLine:        "名稱: <b>%s</b>\n",
	KeyMenuHomeDMHint:           "\n<i>已連線到私聊管理：後續指令將直接作用於此對話。</i>",
	KeyMenuHomeForceCaptchaLine: "\n• 強制人機驗證: <b>%s</b>",
	KeyMenuHomeChallengeTTLLine: "\n• 驗證逾時: <b>%s</b>",
	KeyMenuHomeRateLimitLine:    "\n• 限流保護: <b>%s</b>",
	KeyMenuBtnMode:              "🔀 驗證方式",
	KeyMenuBtnThresh:            "🎯 嚴格程度",
	KeyMenuBtnDims:              "🧩 檢查項目",
	KeyMenuBtnAct:               "⚡ 處理方式",
	KeyMenuBtnLang:              "🌐 允許的語言",
	KeyMenuBtnCache:             "🗄️ 快取設定",
	KeyMenuBtnChallengeTTL:      "⏱️ 驗證逾時: %s",
	KeyMenuBtnRateLimit:         "🛡️ 限流保護: %s",
	KeyMenuBtnBotLang:           "🗣️ 介面語言",
	KeyMenuBtnDM:                "📩 私聊設定",
	KeyMenuBtnDisconnect:        "🔌 中斷連線",

	KeyMenuModeText:            "<b>🔀 選擇驗證方式</b>\n同一個群組只能選其中一種方式：\n\n目前方式: <b>%s</b>\n",
	KeyMenuModeTextChannel:     "<b>🔀 選擇頻道驗證方式</b>\n頻道僅支援審批加入申請或關閉驗證：\n\n目前方式: <b>%s</b>\n",
	KeyMenuModeForceCaptchaLn:  "強制人機驗證: <b>%s</b>（開啟後跳過智慧審核，全部使用網頁人機驗證）\n",
	KeyMenuModeBtnOff:          "關閉",
	KeyMenuModeBtnJR:           "審批入群申請",
	KeyMenuModeBtnPJ:           "入群後驗證",
	KeyMenuModeBtnForceCaptcha: "強制人機驗證",
	KeyMenuThreshText:     "<b>🎯 嚴格程度與攔截標準</b>\n分數越高越容易放行，分數越低越嚴格：\n\n• 廣告/騷擾攔截線: <code>%.2f</code>\n• 機器人/採集攔截線: <code>%.2f</code>\n• 綜合風險攔截線: <code>%.2f</code>\n• 拿不準待定線: <code>%.2f</code>\n• 語言不符攔截線: <code>%.2f</code>",
	KeyMenuPresetRelaxed:  "寬鬆",
	KeyMenuPresetBalanced: "標準",
	KeyMenuPresetStrict:   "嚴格",
	KeyMenuBtnSpamMinus:   "廣告 -",
	KeyMenuBtnSpamPlus:    "廣告 +",
	KeyMenuBtnBotMinus:    "機器人 -",
	KeyMenuBtnBotPlus:     "機器人 +",
	KeyMenuBtnCompMinus:   "綜合 -",
	KeyMenuBtnCompPlus:    "綜合 +",
	KeyMenuBtnBorderMinus: "待定 -",
	KeyMenuBtnBorderPlus:  "待定 +",
	KeyMenuBtnLangMinus:   "語言不符 -",
	KeyMenuBtnLangPlus:    "語言不符 +",

	KeyMenuDimsText:  "<b>🧩 檢查項目開關</b>\n點一下就能開啟或關閉對應檢查：",
	KeyMenuDimSpam:   "廣告/騷擾識別",
	KeyMenuDimBot:    "機器人/採集識別",
	KeyMenuDimLang:   "語言符合",
	KeyMenuDimAuth:   "資料可信度",
	KeyMenuDimAvatar: "頭像圖片檢查",
	KeyMenuActText: "<b>⚡ 處理方式</b>\n" +
		"• 入群後驗證未通過時: <b>%s</b>\n" +
		"• 拿不準時: <b>%s</b>\n" +
		"• 檢查出錯或逾時時: <b>%s</b>\n\n" +
		"<i>%s</i>",
	KeyMenuActTextChannel: "<b>⚡ 處理方式</b>\n" +
		"• 拿不準時: <b>%s</b>\n" +
		"• 檢查出錯或逾時時: <b>%s</b>\n\n" +
		"<i>%s</i>",
	KeyMenuActNotePending:     "說明：選擇「暫不處理」會先保留待審並記錄下來，如需二次驗證可在設定中開啟網頁人機驗證。",
	KeyMenuActNoteWebCaptcha:  "說明：選擇「網頁人機驗證」會引導使用者完成人機驗證，驗證通過後自動放行。",
	KeyMenuActFailKick:        "踢出",
	KeyMenuActFailBan:         "封鎖",
	KeyMenuActFailMute:        "禁言",
	KeyMenuActBPend:           "拿不準: 暫不處理",
	KeyMenuActBPendWebCaptcha: "拿不準: 人機驗證",
	KeyMenuActBRej:            "拿不準: 拒絕",
	KeyMenuActBApp:            "拿不準: 放行",
	KeyMenuActEPend:           "出錯時: 暫不處理",
	KeyMenuActEPendWebCaptcha: "出錯時: 人機驗證",
	KeyMenuActEOpen:           "出錯時: 放行",
	KeyMenuActEClose:          "出錯時: 攔截",
	KeyMenuLangText: "<b>🌐 允許的使用者語言</b>\n" +
		"• 允許的使用者語言（可多選，符合任意一種就通過）: %s\n" +
		"• 語言符合開關: <b>%s</b>%s",
	KeyMenuLangOffHint: "\n<i>⚠️ 「語言符合」檢查現在是關著的，去「檢查項目」裡開啟後才會生效。</i>",
	KeyMenuCacheText: "<b>🗄️ 快取設定</b>\n" +
		"• 快取開關: <b>%s</b>\n" +
		"• 快取時長: <code>%s</code>\n" +
		"• 本群目前快取: <b>%d</b> 筆",
	KeyMenuBtnLangClr:  "🌐 不限語言（清空）",
	KeyMenuBtnCacheOn:  "啟用快取",
	KeyMenuBtnCacheTTL: "快取時長: %s ↻",
	KeyMenuBtnCacheClr: "🧹 清空本群快取",
	KeyMenuTTLText: "<b>⏱️ 驗證逾時時間</b>\n" +
		"• 目前設定: <b>%s</b>\n\n" +
		"使用者需在此時長內完成人機驗證，逾時後將自動按策略處理。\n" +
		"點擊下方按鈕快速選擇，或傳送指令自訂任意時長（範圍 %s ～ %s）：\n" +
		"<code>/setttl 30s</code> | <code>/setttl 2min</code> | <code>/setttl default</code>",
	KeyMenuBtnTTLReset: "↩️ 恢復預設（%s）",
	KeyMenuRLText: "<b>🛡️ 限流保護</b>\n" +
		"• 目前狀態: <b>%s</b>%s\n\n" +
		"開啟後將限制同一使用者短時間內反覆申請或進出，超限自動臨時封鎖一段時間。",
	KeyMenuRLGlobalOffHint: "\n<i>⚠️ 全域設定已關閉限流保護，開啟後才會生效。</i>",
	KeyMenuRLBtnOn:         "開啟",
	KeyMenuRLBtnOff:        "關閉",
	KeyMenuBLangText: "<b>🗣️ 選擇機器人介面語言</b>\n" +
		"目前設定: <b>%s</b>\n\n" +
		"選「自動跟隨 Telegram」時，會按操作者自己的 Telegram 用戶端語言顯示（简体中文 / 繁體中文 / English）。",
	KeyMenuSLangText: "<b>🗣️ 設定機器人介面語言</b>\n" +
		"目前設定: <b>%s</b>\n\n" +
		"也可以直接傳送指令: <code>/setlang auto|zh-hans|zh-hant|en</code>",
	KeyMenuBLangAuto: "自動跟隨 Telegram",

	KeyToastModeOff:           "已關閉驗證",
	KeyToastModeJR:            "已改為審批入群申請",
	KeyToastModePJ:            "已改為入群後驗證",
	KeyToastChannelNoPostJoin: "頻道不支援入群後驗證",
	KeyToastDisconnected:      "已中斷連線",
	KeyToastForceCaptchaOn:  "已開啟強制人機驗證",
	KeyToastForceCaptchaOff: "已關閉強制人機驗證",
	KeyToastPresetRelaxed: "已切換為寬鬆",
	KeyToastPresetBal:     "已切換為標準",
	KeyToastPresetStrict:  "已切換為嚴格",
	KeyToastThreshSpam:    "廣告攔截線 %.2f",
	KeyToastThreshBot:     "機器人攔截線 %.2f",
	KeyToastThreshComp:    "綜合攔截線 %.2f",
	KeyToastThreshBorder:  "待定線 %.2f",
	KeyToastThreshLang:    "語言不符攔截線 %.2f",
	KeyToastDimSpam:       "已切換廣告/騷擾識別",
	KeyToastDimBot:        "已切換機器人/採集識別",
	KeyToastDimLang:       "已切換語言符合",
	KeyToastDimAuth:       "已切換資料可信度",
	KeyToastDimAvatar:     "已切換頭像圖片檢查",
	KeyToastFailAction:    "未通過時: %s",
	KeyToastBorderline:    "拿不準時: %s",
	KeyToastErrorPolicy:   "出錯時: %s",
	KeyToastLangAdded:     "已新增語言: %s",
	KeyToastLangRemoved:   "已移除語言: %s",
	KeyToastLangInvalid:   "語言無效",
	KeyToastLangUnlimited: "已設為不限語言",
	KeyToastCacheToggled:  "已切換快取開關",
	KeyToastCacheTTL:      "快取時長: %s",
	KeyToastCacheCleared:  "已清空 %d 筆快取",
	KeyToastCacheDisabled:     "快取未開啟",
	KeyToastChallengeTTL:      "驗證逾時: %s",
	KeyToastChallengeTTLReset: "已恢復預設逾時: %s",
	KeyToastRateLimitOn:       "已開啟限流保護",
	KeyToastRateLimitOff:      "已關閉限流保護",
	KeyToastBotLangSet:        "介面語言: %s",

	KeyPostJoinVerifying:           "⏳ %s，歡迎入群！正在驗證你的帳號資訊，驗證期間暫時無法發言，請稍候…",
	KeyPostJoinPendingNotice:       "⏳ %s，目前暫時無法自動完成入群驗證，驗證期間暫時無法發言。請等待群組管理員點擊下方按鈕處理。",
	KeyPostJoinBtnAdminApprove:     "✅ 通過",
	KeyPostJoinBtnAdminReject:      "🚫 拒絕",
	KeyPostJoinToastApproved:       "✅ 已通過該成員的入群驗證",
	KeyPostJoinToastRejected:       "🚫 已拒絕並處理該成員",
	KeyPostJoinToastAlreadyHandled: "ℹ️ 該驗證已被處理或已失效",
	KeyPostJoinToastUserLeft:       "ℹ️ 該用戶已不在群組中",
	KeyPostJoinToastActionFailed:   "⚠️ 操作失敗，請檢查機器人管理員權限",
	KeyFallbackDMJoinPrompt:        "<b>🛡 入群人機驗證</b>\n你正在申請加入群組 <b>%s</b>。\n\n為了確認你是真人用戶，請在 <b>%s</b> 內點擊下方按鈕完成驗證。逾時未驗證將自動拒絕本次申請。",
	KeyFallbackDMJoinPromptChannel: "<b>🛡 頻道人機驗證</b>\n你正在申請加入頻道 <b>%s</b>。\n\n為了確認你是真人用戶，請在 <b>%s</b> 內點擊下方按鈕完成驗證。逾時未驗證將自動拒絕本次申請。",
	KeyFallbackGroupPostJoinPrompt: "👋 %s，歡迎入群！\n請在 <b>%s</b> 內點擊下方按鈕完成人機驗證，通過後即可正常發言。逾時未完成將會被移出群組。",
	KeyFallbackBtnVerify:           "🛡 完成人機驗證",
	KeyFallbackDMApproved:          "✅ 你已通過群組 <b>%s</b> 的人機驗證，歡迎加入！",
	KeyFallbackDMApprovedChannel:   "✅ 你已通過頻道 <b>%s</b> 的人機驗證，歡迎加入！",
	KeyFallbackDMExpired:           "⌛ 群組 <b>%s</b> 的驗證連結已過期，請重新申請入群。",
	KeyFallbackDMExpiredChannel:    "⌛ 頻道 <b>%s</b> 的驗證連結已過期，請重新申請加入頻道。",
	KeyFallbackDMRejected:          "🚫 群組 <b>%s</b> 的入群申請未通過。",
	KeyFallbackDMRejectedChannel:   "🚫 你加入頻道 <b>%s</b> 的申請未通過。",
	KeyFallbackDMClosed:            "ℹ️ 群組 <b>%s</b> 的入群申請已被管理員處理或已失效，本次驗證已結束。",
	KeyFallbackDMClosedChannel:     "ℹ️ 你加入頻道 <b>%s</b> 的申請已被管理員處理或已失效，本次驗證已結束。",
}
