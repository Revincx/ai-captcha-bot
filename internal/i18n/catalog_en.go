package i18n

var catalogEN = map[Key]string{
	KeyCommonOn:        "On",
	KeyCommonOff:       "Off",
	KeyCommonUnlimited: "Any",
	KeyCommonNotSet:    "Not set",
	KeyCommonClosed:    "Closed",
	KeyCommonBack:      "⬅️ Back",
	KeyCommonClose:     "✖️ Close",
	KeyCommonInvalidOp: "Invalid action",
	KeyCommonReadErr:   "Failed to load group settings.",
	KeyCommonSaveErr:   "Failed to save settings.",
	KeyCommonAuto:      "Auto (follow Telegram)",
	KeyCommonAutoFmt:   "Auto (%s)",

	KeyDurationDays:    "%dd",
	KeyDurationHours:   "%dh",
	KeyDurationMinutes: "%dm",
	KeyDurationSeconds: "%ds",

	KeyCacheKeyUserGroup:    "User & Group",
	KeyCacheKeyProfileAware: "Re-check on profile change",

	KeyRiskSafe:          "Safe",
	KeyRiskSuspicious:    "Suspicious",
	KeyRiskHigh:          "High risk",
	KeyCustomRuleApprove: "Priority Approve",
	KeyCustomRuleReject:  "Priority Reject",
	KeyCustomRuleNoMatch: "No match",
	KeyLangOther:         "Other",
	KeyLangUnknown:    "Unknown",

	KeyModeOff:           "Off",
	KeyModeJoinRequest:   "Join Request Approval",
	KeyModePostJoin:      "Post-Join Verification",
	KeyFailKick:          "Kick",
	KeyFailBan:           "Ban",
	KeyFailMute:          "Mute",
	KeyBorderlinePending:           "Keep Pending",
	KeyBorderlinePendingWebCaptcha: "Web Captcha",
	KeyBorderlineReject:            "Reject",
	KeyBorderlineApprove:           "Approve",
	KeyErrorPending:                "Keep Pending",
	KeyErrorPendingWebCaptcha:      "Web Captcha",
	KeyErrorFailOpen:               "Fail Open (Approve)",
	KeyErrorFailClosed:             "Fail Closed (Reject)",
	KeyVerdictApprove:              "✅ Approve",
	KeyVerdictBorderline:           "🟡 Pending (Borderline)",
	KeyVerdictBorderlineWebCaptcha: "🟡 Needs Web Captcha",
	KeyVerdictReject:               "🚫 Reject",

	KeyAuthGroupOnly:          "Please run this command in a group, or send /settings in the group and tap \"DM Setup\".",
	KeyAuthGroupOrConnect:     "Please connect to a group or channel first via <code>/settings &lt;chat_id&gt;</code> (or <code>/config &lt;chat_id&gt;</code>) in private chat, or run this command directly inside a group.",
	KeyAuthAdminOnly:          "⛔ Only administrators can use this command.",
	KeyAuthAdminOnlyDM:        "⛔ You are not an administrator of that group or channel.",
	KeyAuthAdminOnlyCB:        "Admins only",
	KeyPermHeader:             "⚠️ Permission Warnings",
	KeyPermFetchFailed:        "Unable to inspect bot permissions. Please confirm the bot is still in the group.",
	KeyPermFetchFailedChannel: "Unable to inspect bot permissions. Please confirm the bot is still in the channel.",
	KeyPermNotAdmin:           "The bot is not a group administrator yet. Please promote it first.",
	KeyPermNotAdminChannel:    "The bot is not a channel administrator yet. Please promote it first.",
	KeyPermNeedInvite:         "join_request mode requires \"Invite Users\" permission to approve/decline join requests.",
	KeyPermNeedInviteChannel:  "Approving channel join requests requires \"Invite Users\" permission.",
	KeyPermNeedRestrict:       "post_join mode requires \"Restrict Members\" permission.",
	KeyPermSuggestDelete:      "Enabling \"Delete Messages\" is recommended to clean up command prompts.",

	KeyChatTypeChannel:       "Channel",
	KeyChatTypeGroup:         "Group",
	KeyDMConnectedHint:       "🔗 Target %s: <b>%s</b> (<code>%d</code>)\n\n",
	KeyCmdConnectUsage:       "Usage: <code>/settings &lt;chat_id&gt;</code> (e.g. <code>-1001234567890</code> or <code>@channel</code>)\nDisconnect: <code>/settings disconnect</code>",
	KeyCmdConnectDMOnly:      "Please run <code>/settings &lt;chat_id&gt;</code> in a private chat with the bot to connect another group or channel.",
	KeyCmdConnectNotFound:    "⚠️ Chat not found. Make sure the bot has been added to that group or channel and the ID is correct.",
	KeyCmdConnectInvalidType: "⚠️ Only groups, supergroups, and channels can be connected.",
	KeyCmdDisconnected:       "✅ Disconnected from the active chat.",
	KeyCmdNotConnected:       "ℹ️ You are not currently connected to any group or channel.",

	KeyCmdStartWelcome: "<b>👋 AI Captcha Bot</b>\n" +
		"AI-powered Telegram group and private channel join verification bot.\n\n" +
		"• Add this bot to your group or channel as an administrator\n" +
		"• Send /settings in a group to open the configuration panel\n" +
		"• To manage a private channel (or remotely manage a group), send <code>/settings &lt;chat_id&gt;</code> in DM\n" +
		"• Groups support <code>join_request</code> or <code>post_join</code>; channels support <code>join_request</code> only\n" +
		"• Use /setlang to change the bot display language (auto-detects from Telegram by default)\n" +
		"• Use /help for full command usage",
	KeyCmdHelp: "<b>📖 Commands &amp; Permissions</b>\n\n" +
		"<b>Admin Commands</b>\n" +
		"/settings or /config — Open settings panel\n" +
		"/mode [off|join_request|post_join] — View or switch verification mode\n" +
		"/status — View settings, cache, and 24h stats\n" +
		"/check [user_id] — Dry-run user risk scoring\n" +
		"/cache [stats|clear [user_id]] — View or clear cache\n" +
		"/setlang [auto|zh-hans|zh-hant|en] — Set bot display language\n" +
		"/setrules &lt;rules|clear&gt; — Set custom rules\n\n" +
		"<b>Required Admin Permissions</b>\n" +
		"• <code>join_request</code>: Invite Users\n" +
		"• <code>post_join</code>: Restrict Members\n" +
		"• Recommended: Delete Messages",
	KeyCmdHelpForceCaptcha:        "\n/forcecaptcha [on|off] — Toggle Force Web Captcha",
	KeyCmdHelpSetTTL:              "\n/setttl [duration|default] — Set verification timeout",
	KeyCmdModeCurrent:             "Current mode: <b>%s</b>\nOptions: <code>off</code> | <code>join_request</code> | <code>post_join</code> (mutually exclusive)",
	KeyCmdModeCurrentChannel:      "Current mode: <b>%s</b>\nChannel options: <code>off</code> | <code>join_request</code>\nChannels do not support post_join mode.",
	KeyCmdModeInvalid:             "Invalid mode. Use: <code>off</code>, <code>join_request</code>, or <code>post_join</code>.",
	KeyCmdModeInvalidChannel:      "Invalid mode for a channel. Use: <code>off</code> or <code>join_request</code>.",
	KeyCmdModeChannelNoPJ:         "⚠️ Channels do not support <code>post_join</code> mode. Use <code>off</code> or <code>join_request</code>.",
	KeyCmdModeSwitchFail:          "Failed to switch mode.",
	KeyCmdModeSwitched:            "✅ Verification mode switched to: <b>%s</b>\n",
	KeyCmdForceCaptchaUnavailable: "Web Captcha is not enabled on this bot, so Force Captcha is unavailable.",
	KeyCmdForceCaptchaCurrent:     "Force Web Captcha: <b>%s</b>\nUsage: <code>/forcecaptcha on</code> | <code>/forcecaptcha off</code>\nWhen enabled, AI scoring is skipped and all joins require Web Captcha.",
	KeyCmdForceCaptchaInvalid:     "Invalid argument. Use: <code>on</code> or <code>off</code>.",
	KeyCmdForceCaptchaUpdated:     "✅ Force Web Captcha set to: <b>%s</b>",
	KeyCmdSetTTLUnavailable:       "Web Captcha is not enabled on this bot, so verification timeout settings are unavailable.",
	KeyCmdSetTTLInvalid:           "Invalid duration format.\nUsage: <code>/setttl 30s</code> | <code>/setttl 2min</code> | <code>/setttl 5m</code> | <code>/setttl 1h</code> | <code>/setttl default</code>",
	KeyCmdSetTTLRange:             "Verification timeout must be between <b>%s</b> and <b>%s</b>.",
	KeyCmdSetTTLUpdated:           "✅ Verification timeout updated to: <b>%s</b>",
	KeyCmdSetTTLReset:             "✅ Verification timeout reset to default: <b>%s</b>",
	KeyCmdCheckUsage:      "Usage: reply to a user's message with /check, or send <code>/check &lt;user_id&gt;</code>.",
	KeyCmdCheckNotFound:   "⚠️ User not found. The bot may not have seen this user yet, or the user ID does not exist.",
	KeyCmdCheckNotUser:    "⚠️ Only regular Telegram users can be checked (bots, channels, and groups are not supported).",
	KeyCmdCheckFailed:     "⚠️ Evaluation failed. Please try again later.",
	KeyCmdCheckAIDisabled: "ℹ️ Automated AI evaluation is disabled; all verifications go directly to Web Captcha.",
	KeyCmdCacheStats: "<b>🗄️ Cache Status</b>\nEnabled: %s | TTL: %s | Key Mode: <code>%s</code>\nActive entries in this group: <b>%d</b>\n\n" +
		"Clear commands:\n<code>/cache clear</code> — Clear group\n<code>/cache clear &lt;user_id&gt;</code> — Clear user",
	KeyCmdCacheDisabled:   "Cache is disabled.",
	KeyCmdCacheBadUserID:  "Invalid user_id.",
	KeyCmdCacheClearFail:  "Failed to clear cache.",
	KeyCmdCacheClearedUsr: "✅ Cleared cache for user <code>%d</code> (%d entries).",
	KeyCmdCacheClearedGrp: "✅ Cleared cache for this group (%d entries).",
	KeyCmdCacheUsage:      "Usage: <code>/cache stats</code> | <code>/cache clear [user_id]</code>",
	KeyCmdSetLangInvalid:  "Invalid language.\nUsage: <code>/setlang auto</code> | <code>zh-hans</code> | <code>zh-hant</code> | <code>en</code>",
	KeyCmdSetLangUpdated:  "✅ Bot display language updated to: <b>%s</b>",
	KeyCmdSetRulesCur:    "Current custom rules: <i>%s</i>\nUsage: <code>/setrules rules</code> or <code>/setrules clear</code>",
	KeyCmdSetRulesTooLng: "Custom rules must be within 600 characters.",
	KeyCmdSetRulesClr:    "✅ Custom group rules cleared.",
	KeyCmdSetRulesSet:    "✅ Custom group rules updated:\n<i>%s</i>",

	KeyReportEvalTitle:    "<b>🔍 AI Admission Evaluation Report</b>\n",
	KeyReportEvalUser:     "User: <b>%s</b> (<code>%d</code>)\n",
	KeyReportEvalUsername: "Username: @%s\n",
	KeyReportEvalBio:          "Bio: <i>%s</i>\n",
	KeyReportEvalPersonalChat: "Personal channel: %s\n",
	KeyReportEvalAudios:       "Profile audios: %d\n",
	KeyReportEvalGifts:        "Profile gifts: %d\n",
	KeyReportEvalAvatar:       "Profile photos: %d",
	KeyReportEvalAvatarIn: " (photo analyzed)",
	KeyReportEvalVerdict:  "Verdict: <b>%s</b>\n",
	KeyReportEvalComp:     "Composite risk: <code>%s</code> <b>%.2f</b>\n\n",
	KeyReportEvalCustomR:  "• Custom rules: <b>%s</b> (conf %.2f)\n",
	KeyReportEvalSpam:     "• Spam risk: <code>%s</code> %.2f (conf %.2f)\n",
	KeyReportEvalBot:      "• Crawling/Bot risk: <code>%s</code> %.2f (conf %.2f)\n",
	KeyReportEvalLangMat:  "• Language match: <code>%s</code> %.2f (conf %.2f)\n",
	KeyReportEvalLangDet:  "• Detected language: <code>%s</code> (conf %.2f)\n",
	KeyReportEvalAuth:     "• Authenticity: <code>%s</code> %.2f (conf %.2f)\n",
	KeyReportEvalAvatarR:  "• Avatar risk: <code>%s</code> %.2f (conf %.2f)\n",
	KeyReportEvalOverall:  "• Overall tier: <code>%s</code> (conf %.2f)\n",
	KeyReportEvalReasons:  "\nTriggered reasons:\n",
	KeyReportEvalLive:     "Live",
	KeyReportEvalCached:   "Cached",
	KeyReportEvalMeta:     "\nSource: %s | Latency: %dms",

	KeyReportStatusTitle:        "<b>📊 Group Verification Status</b>\n",
	KeyReportStatusTitleChannel: "<b>📊 Channel Verification Status</b>\n",
	KeyReportStatusTitleLine:    "Name: <b>%s</b>\n",
	KeyReportStatusChatID:       "Chat ID: <code>%d</code>\n",
	KeyReportStatusChannelID:    "Channel ID: <code>%d</code>\n",
	KeyReportStatusMode:         "Mode: <b>%s</b>\n",
	KeyReportStatusForceCaptcha: "Force Web Captcha: <b>%s</b>\n",
	KeyReportStatusChallengeTTL: "Verification timeout: <b>%s</b>\n",
	KeyReportStatusRateLimit:    "Rate limit: <b>%s</b>\n",
	KeyReportStatusBotLn:        "Bot language: <b>%s</b>\n",
	KeyReportStatusUsrLn:  "Allowed user languages: %s\n",
	KeyReportStatusCache:          "Cache: %s (TTL %s, %d active)\n",
	KeyReportStatusPend:           "Pending verifications: %d\n",
	KeyReportStatusPendWebCaptcha: "Active Web Captcha verifications: %d\n",
	KeyReportStatusPolicy:         "Borderline: %s | On error: %s\n",
	KeyReportStatusFailA:  "post_join reject action: %s\n",
	KeyReportStatusThresh: "Thresholds: spam=%.2f | bot=%.2f | lang_mismatch=%.2f | composite=%.2f | borderline=%.2f\n",
	KeyReportStatusRules:  "Custom rules: <i>%s</i>\n",
	KeyReportStatus24h:    "\n<b>Last 24 Hours</b>\n",
	KeyReportStatusTotal:  "Total: %d | ✅ %d | 🚫 %d | 🟡 %d | ⚠️ %d\n",
	KeyReportStatusHit:    "Cache hit rate: %.1f%% (%d/%d)\n",

	KeyMenuHomeText: "<b>⚙️ AI Captcha Bot Settings</b>\n" +
		"Chat ID: <code>%d</code>\n" +
		"• Mode: <b>%s</b>\n" +
		"• Bot language: <b>%s</b>\n" +
		"• Allowed user languages: %s\n" +
		"• Cache: %s (TTL %s)\n" +
		"• Borderline: %s | Error: %s",
	KeyMenuHomeTextChannel: "<b>⚙️ Channel Approval Settings</b>\n" +
		"Channel ID: <code>%d</code>\n" +
		"• Mode: <b>%s</b>\n" +
		"• Bot language: <b>%s</b>\n" +
		"• Allowed user languages: %s\n" +
		"• Cache: %s (TTL %s)\n" +
		"• Borderline: %s | Error: %s",
	KeyMenuHomeTitleLine:        "Name: <b>%s</b>\n",
	KeyMenuHomeDMHint:           "\n<i>Connected in DM: subsequent commands apply to this chat.</i>",
	KeyMenuHomeForceCaptchaLine: "\n• Force Web Captcha: <b>%s</b>",
	KeyMenuHomeChallengeTTLLine: "\n• Verification timeout: <b>%s</b>",
	KeyMenuHomeRateLimitLine:    "\n• Rate limit: <b>%s</b>",
	KeyMenuBtnMode:              "🔀 Mode",
	KeyMenuBtnThresh:            "🎯 Thresholds",
	KeyMenuBtnDims:              "🧩 Dimensions",
	KeyMenuBtnAct:               "⚡ Actions",
	KeyMenuBtnLang:              "🌐 User Languages",
	KeyMenuBtnCache:             "🗄️ Cache",
	KeyMenuBtnChallengeTTL:      "⏱️ Timeout: %s",
	KeyMenuBtnRateLimit:         "🛡️ Rate Limit: %s",
	KeyMenuBtnBotLang:           "🗣️ Language",
	KeyMenuBtnDM:                "📩 DM Setup",
	KeyMenuBtnDisconnect:        "🔌 Disconnect",

	KeyMenuModeText:            "<b>🔀 Verification Mode (Mutually Exclusive)</b>\nEach group can enable only one mode at a time.\n\nCurrent mode: <b>%s</b>\n",
	KeyMenuModeTextChannel:     "<b>🔀 Channel Verification Mode</b>\nChannels only support join request approval or off.\n\nCurrent mode: <b>%s</b>\n",
	KeyMenuModeForceCaptchaLn:  "Force Web Captcha: <b>%s</b> (skips AI evaluation and always requires Web Captcha)\n",
	KeyMenuModeBtnOff:          "Off (off)",
	KeyMenuModeBtnJR:           "Join Request (join_request)",
	KeyMenuModeBtnPJ:           "Post-Join (post_join)",
	KeyMenuModeBtnForceCaptcha: "Force Web Captcha",
	KeyMenuThreshText:     "<b>🎯 Thresholds &amp; Presets</b>\n• Spam reject: <code>%.2f</code>\n• Crawling Bot reject: <code>%.2f</code>\n• Composite reject: <code>%.2f</code>\n• Borderline: <code>%.2f</code>\n• Language mismatch: <code>%.2f</code>",
	KeyMenuPresetRelaxed:  "Relaxed",
	KeyMenuPresetBalanced: "Balanced",
	KeyMenuPresetStrict:   "Strict",
	KeyMenuBtnSpamMinus:   "Spam -",
	KeyMenuBtnSpamPlus:    "Spam +",
	KeyMenuBtnBotMinus:    "Bot -",
	KeyMenuBtnBotPlus:     "Bot +",
	KeyMenuBtnCompMinus:   "Comp -",
	KeyMenuBtnCompPlus:    "Comp +",
	KeyMenuBtnBorderMinus: "Border -",
	KeyMenuBtnBorderPlus:  "Border +",
	KeyMenuBtnLangMinus:   "Lang Mismatch -",
	KeyMenuBtnLangPlus:    "Lang Mismatch +",

	KeyMenuDimsText:  "<b>🧩 Scoring Dimensions</b>\nToggle individual evaluation dimensions:",
	KeyMenuDimSpam:   "Spamming",
	KeyMenuDimBot:    "Crawling Bot",
	KeyMenuDimLang:   "Language Match",
	KeyMenuDimAuth:   "Authenticity",
	KeyMenuDimAvatar: "Avatar Image Check",
	KeyMenuActText: "<b>⚡ Enforcement Policies</b>\n" +
		"• post_join reject action: <b>%s</b>\n" +
		"• Borderline (uncertain): <b>%s</b>\n" +
		"• Error / Timeout: <b>%s</b>\n\n" +
		"<i>%s</i>",
	KeyMenuActTextChannel: "<b>⚡ Enforcement Policies</b>\n" +
		"• Borderline (uncertain): <b>%s</b>\n" +
		"• Error / Timeout: <b>%s</b>\n\n" +
		"<i>%s</i>",
	KeyMenuActNotePending:     "Note: \"Keep Pending\" holds entries in the database; enable Web Captcha in config to prompt users for a human check.",
	KeyMenuActNoteWebCaptcha:  "Note: \"Web Captcha\" prompts users to complete a human check and automatically approves them once passed.",
	KeyMenuActFailKick:        "Kick",
	KeyMenuActFailBan:         "Ban",
	KeyMenuActFailMute:        "Mute",
	KeyMenuActBPend:           "BL: Pending",
	KeyMenuActBPendWebCaptcha: "BL: Captcha",
	KeyMenuActBRej:            "BL: Reject",
	KeyMenuActBApp:            "BL: Approve",
	KeyMenuActEPend:           "Err: Pending",
	KeyMenuActEPendWebCaptcha: "Err: Captcha",
	KeyMenuActEOpen:           "Err: Open",
	KeyMenuActEClose:          "Err: Reject",
	KeyMenuLangText: "<b>🌐 Allowed User Languages</b>\n" +
		"• Allowed user languages (match any): %s\n" +
		"• Language check: <b>%s</b>%s",
	KeyMenuLangOffHint: "\n<i>⚠️ Language match dimension is currently disabled. Enable it under Dimensions to apply.</i>",
	KeyMenuCacheText: "<b>🗄️ Cache Settings</b>\n" +
		"• Cache enabled: <b>%s</b>\n" +
		"• Cache TTL: <code>%s</code>\n" +
		"• Active entries: <b>%d</b>",
	KeyMenuBtnLangClr:  "🌐 Any Language (Clear)",
	KeyMenuBtnCacheOn:  "Enable Cache",
	KeyMenuBtnCacheTTL: "TTL: %s ↻",
	KeyMenuBtnCacheClr: "🧹 Clear Group Cache",
	KeyMenuTTLText: "<b>⏱️ Verification Timeout</b>\n" +
		"• Current timeout: <b>%s</b>\n\n" +
		"Users must complete Web Captcha within this window before timing out.\n" +
		"Tap a preset below or run a custom command (%s – %s):\n" +
		"<code>/setttl 30s</code> | <code>/setttl 2min</code> | <code>/setttl default</code>",
	KeyMenuBtnTTLReset: "↩️ Default (%s)",
	KeyMenuRLText: "<b>🛡️ Rate Limit Protection</b>\n" +
		"• Status: <b>%s</b>%s\n\n" +
		"Limits repeated join requests or leave/rejoin bursts from the same user and temporarily bans repeat offenders.",
	KeyMenuRLGlobalOffHint: "\n<i>⚠️ Global rate limiting is disabled in server config; enable it there to take effect.</i>",
	KeyMenuRLBtnOn:         "Enable",
	KeyMenuRLBtnOff:        "Disable",
	KeyMenuBLangText: "<b>🗣️ Bot Display Language</b>\n" +
		"Current setting: <b>%s</b>\n\n" +
		"When set to \"Auto (follow Telegram)\", the bot follows the interacting user's Telegram language (简体中文 / 繁體中文 / English).",
	KeyMenuSLangText: "<b>🗣️ Set Bot Display Language</b>\n" +
		"Current setting: <b>%s</b>\n\n" +
		"Or run: <code>/setlang auto|zh-hans|zh-hant|en</code>",
	KeyMenuBLangAuto: "Auto (follow Telegram)",

	KeyToastModeOff:           "Verification disabled",
	KeyToastModeJR:            "Switched to join_request mode",
	KeyToastModePJ:            "Switched to post_join mode",
	KeyToastChannelNoPostJoin: "Channels do not support post_join mode",
	KeyToastDisconnected:      "Disconnected",
	KeyToastForceCaptchaOn:  "Force Web Captcha enabled",
	KeyToastForceCaptchaOff: "Force Web Captcha disabled",
	KeyToastPresetRelaxed: "Preset applied: Relaxed",
	KeyToastPresetBal:     "Preset applied: Balanced",
	KeyToastPresetStrict:  "Preset applied: Strict",
	KeyToastThreshSpam:    "Spam threshold %.2f",
	KeyToastThreshBot:     "Bot threshold %.2f",
	KeyToastThreshComp:    "Composite reject %.2f",
	KeyToastThreshBorder:  "Borderline %.2f",
	KeyToastThreshLang:    "Language mismatch %.2f",
	KeyToastDimSpam:       "Toggled Spam check",
	KeyToastDimBot:        "Toggled Crawling Bot check",
	KeyToastDimLang:       "Toggled Language match",
	KeyToastDimAuth:       "Toggled Authenticity check",
	KeyToastDimAvatar:     "Toggled Avatar check",
	KeyToastFailAction:    "post_join action: %s",
	KeyToastBorderline:    "Borderline: %s",
	KeyToastErrorPolicy:   "On error: %s",
	KeyToastLangAdded:     "Added language: %s",
	KeyToastLangRemoved:   "Removed language: %s",
	KeyToastLangInvalid:   "Invalid language code",
	KeyToastLangUnlimited: "User languages: Any",
	KeyToastCacheToggled:  "Toggled cache",
	KeyToastCacheTTL:      "Cache TTL: %s",
	KeyToastCacheCleared:  "Cleared %d cached entries",
	KeyToastCacheDisabled:     "Cache is disabled",
	KeyToastChallengeTTL:      "Timeout: %s",
	KeyToastChallengeTTLReset: "Reset to default: %s",
	KeyToastRateLimitOn:       "Rate limit enabled",
	KeyToastRateLimitOff:      "Rate limit disabled",
	KeyToastBotLangSet:        "Bot language: %s",

	KeyPostJoinVerifying:           "⏳ Welcome, %s! Verifying your account, please wait a moment. Messaging is temporarily restricted until verification completes.",
	KeyPostJoinPendingNotice:       "⏳ %s, automatic verification could not be completed right now and messaging is temporarily restricted. Please wait for a group administrator to approve or reject below.",
	KeyPostJoinBtnAdminApprove:     "✅ Approve",
	KeyPostJoinBtnAdminReject:      "🚫 Reject",
	KeyPostJoinToastApproved:       "✅ Approved member",
	KeyPostJoinToastRejected:       "🚫 Rejected member",
	KeyPostJoinToastAlreadyHandled: "ℹ️ Already handled or expired",
	KeyPostJoinToastUserLeft:       "ℹ️ User is no longer in the group",
	KeyPostJoinToastActionFailed:   "⚠️ Action failed; please check bot admin permissions",
	KeyFallbackDMJoinPrompt:        "<b>🛡 Join Verification</b>\nYou requested to join <b>%s</b>.\n\nPlease tap the button below within <b>%s</b> to complete a quick human check. Unverified requests are automatically declined after timeout.",
	KeyFallbackDMJoinPromptChannel: "<b>🛡 Channel Verification</b>\nYou requested to join the channel <b>%s</b>.\n\nPlease tap the button below within <b>%s</b> to complete a quick human check. Unverified requests are automatically declined after timeout.",
	KeyFallbackGroupPostJoinPrompt: "👋 Welcome, %s!\nPlease tap the button below within <b>%s</b> to complete a quick human check and unlock messaging. Otherwise you will be removed from the group.",
	KeyFallbackBtnVerify:           "🛡 Verify Now",
	KeyFallbackDMApproved:          "✅ Your verification for <b>%s</b> is complete. Welcome!",
	KeyFallbackDMApprovedChannel:   "✅ Your verification for channel <b>%s</b> is complete. Welcome!",
	KeyFallbackDMExpired:           "⌛ Your verification link for <b>%s</b> has expired. Please request to join again.",
	KeyFallbackDMExpiredChannel:    "⌛ Your verification link for channel <b>%s</b> has expired. Please request to join the channel again.",
	KeyFallbackDMRejected:          "🚫 Your join request for <b>%s</b> was not approved.",
	KeyFallbackDMRejectedChannel:   "🚫 Your request to join channel <b>%s</b> was not approved.",
	KeyFallbackDMClosed:            "ℹ️ Your join request for <b>%s</b> was already handled or is no longer active.",
	KeyFallbackDMClosedChannel:     "ℹ️ Your request to join channel <b>%s</b> was already handled or is no longer active.",
}
