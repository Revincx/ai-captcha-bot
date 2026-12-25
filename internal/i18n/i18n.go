package i18n

import (
	"fmt"
	"strings"
)

// Locale represents a supported Bot UI display language.
type Locale string

const (
	LocaleZhHans Locale = "zh-hans"
	LocaleZhHant Locale = "zh-hant"
	LocaleEN     Locale = "en"

	// BotLangAuto delegates locale selection to the interacting Telegram user's language_code.
	BotLangAuto = "auto"
)

// Key identifies a localized message template.
type Key string

const (
	// Common
	KeyCommonOn        Key = "common.on"
	KeyCommonOff       Key = "common.off"
	KeyCommonUnlimited Key = "common.unlimited"
	KeyCommonNotSet    Key = "common.not_set"
	KeyCommonClosed    Key = "common.closed"
	KeyCommonBack      Key = "common.back"
	KeyCommonClose     Key = "common.close"
	KeyCommonInvalidOp Key = "common.invalid_op"
	KeyCommonReadErr   Key = "common.read_err"
	KeyCommonSaveErr   Key = "common.save_err"
	KeyCommonAuto      Key = "common.auto"
	KeyCommonAutoFmt   Key = "common.auto_fmt"

	// Durations
	KeyDurationDays    Key = "duration.days"
	KeyDurationHours   Key = "duration.hours"
	KeyDurationMinutes Key = "duration.minutes"
	KeyDurationSeconds Key = "duration.seconds"

	// Cache key modes
	KeyCacheKeyUserGroup    Key = "cache.key.user_group"
	KeyCacheKeyProfileAware Key = "cache.key.profile_aware"

	// Risk tiers & fallback language names
	KeyRiskSafe          Key = "risk.safe"
	KeyRiskSuspicious    Key = "risk.suspicious"
	KeyRiskHigh          Key = "risk.high"
	KeyCustomRuleApprove Key = "custom_rule.approve"
	KeyCustomRuleReject  Key = "custom_rule.reject"
	KeyCustomRuleNoMatch Key = "custom_rule.no_match"
	KeyLangOther         Key = "lang.other"
	KeyLangUnknown    Key = "lang.unknown"

	// Modes / Actions / Policies / Verdicts
	KeyModeOff           Key = "mode.off"
	KeyModeJoinRequest   Key = "mode.join_request"
	KeyModePostJoin      Key = "mode.post_join"
	KeyFailKick          Key = "fail.kick"
	KeyFailBan           Key = "fail.ban"
	KeyFailMute          Key = "fail.mute"
	KeyBorderlinePending           Key = "borderline.pending"
	KeyBorderlinePendingWebCaptcha Key = "borderline.pending.web_captcha"
	KeyBorderlineReject            Key = "borderline.reject"
	KeyBorderlineApprove           Key = "borderline.approve"
	KeyErrorPending                Key = "error.pending"
	KeyErrorPendingWebCaptcha      Key = "error.pending.web_captcha"
	KeyErrorFailOpen               Key = "error.fail_open"
	KeyErrorFailClosed             Key = "error.fail_closed"
	KeyVerdictApprove              Key = "verdict.approve"
	KeyVerdictBorderline           Key = "verdict.borderline"
	KeyVerdictBorderlineWebCaptcha Key = "verdict.borderline.web_captcha"
	KeyVerdictReject               Key = "verdict.reject"

	// Auth & Permissions
	KeyAuthGroupOnly          Key = "auth.group_only"
	KeyAuthGroupOrConnect     Key = "auth.group_or_connect"
	KeyAuthAdminOnly          Key = "auth.admin_only"
	KeyAuthAdminOnlyDM        Key = "auth.admin_only_dm"
	KeyAuthAdminOnlyCB        Key = "auth.admin_only_cb"
	KeyPermHeader             Key = "perm.header"
	KeyPermFetchFailed        Key = "perm.fetch_failed"
	KeyPermFetchFailedChannel Key = "perm.fetch_failed.channel"
	KeyPermNotAdmin           Key = "perm.not_admin"
	KeyPermNotAdminChannel    Key = "perm.not_admin.channel"
	KeyPermNeedInvite          Key = "perm.need_invite"
	KeyPermNeedInviteChannel   Key = "perm.need_invite.channel"
	KeyPermNeedRestrict        Key = "perm.need_restrict"
	KeyPermNeedRestrictJoinBan Key = "perm.need_restrict.join_ban"
	KeyPermSuggestDelete       Key = "perm.suggest_delete"

	// Chat types & DM connections
	KeyChatTypeChannel       Key = "chat_type.channel"
	KeyChatTypeGroup         Key = "chat_type.group"
	KeyDMConnectedHint       Key = "dm.connected_hint"
	KeyCmdConnectUsage       Key = "cmd.connect.usage"
	KeyCmdConnectDMOnly      Key = "cmd.connect.dm_only"
	KeyCmdConnectNotFound    Key = "cmd.connect.not_found"
	KeyCmdConnectInvalidType Key = "cmd.connect.invalid_type"
	KeyCmdDisconnected       Key = "cmd.connect.disconnected"
	KeyCmdNotConnected       Key = "cmd.connect.not_connected"

	// Commands
	KeyCmdStartWelcome       Key = "cmd.start.welcome"
	KeyCmdHelp               Key = "cmd.help"
	KeyCmdHelpForceCaptcha   Key = "cmd.help.force_captcha"
	KeyCmdHelpSetTTL         Key = "cmd.help.setttl"
	KeyCmdModeCurrent        Key = "cmd.mode.current"
	KeyCmdModeCurrentChannel Key = "cmd.mode.current.channel"
	KeyCmdModeInvalid        Key = "cmd.mode.invalid"
	KeyCmdModeInvalidChannel Key = "cmd.mode.invalid.channel"
	KeyCmdModeChannelNoPJ    Key = "cmd.mode.channel_no_post_join"
	KeyCmdModeSwitchFail     Key = "cmd.mode.switch_fail"
	KeyCmdModeSwitched       Key = "cmd.mode.switched"
	KeyCmdForceCaptchaUnavailable Key = "cmd.force_captcha.unavailable"
	KeyCmdForceCaptchaCurrent     Key = "cmd.force_captcha.current"
	KeyCmdForceCaptchaInvalid     Key = "cmd.force_captcha.invalid"
	KeyCmdForceCaptchaUpdated     Key = "cmd.force_captcha.updated"
	KeyCmdSetTTLUnavailable       Key = "cmd.setttl.unavailable"
	KeyCmdSetTTLInvalid           Key = "cmd.setttl.invalid"
	KeyCmdSetTTLRange             Key = "cmd.setttl.range"
	KeyCmdSetTTLUpdated           Key = "cmd.setttl.updated"
	KeyCmdSetTTLReset             Key = "cmd.setttl.reset"
	KeyCmdCheckUsage      Key = "cmd.check.usage"
	KeyCmdCheckNotFound   Key = "cmd.check.not_found"
	KeyCmdCheckNotUser    Key = "cmd.check.not_user"
	KeyCmdCheckFailed     Key = "cmd.check.failed"
	KeyCmdCheckAIDisabled Key = "cmd.check.ai_disabled"
	KeyCmdCacheStats      Key = "cmd.cache.stats"
	KeyCmdCacheDisabled   Key = "cmd.cache.disabled"
	KeyCmdCacheBadUserID  Key = "cmd.cache.bad_user_id"
	KeyCmdCacheClearFail  Key = "cmd.cache.clear_fail"
	KeyCmdCacheClearedUsr Key = "cmd.cache.cleared_user"
	KeyCmdCacheClearedGrp Key = "cmd.cache.cleared_group"
	KeyCmdCacheUsage      Key = "cmd.cache.usage"
	KeyCmdSetLangInvalid  Key = "cmd.setlang.invalid"
	KeyCmdSetLangUpdated  Key = "cmd.setlang.updated"
	KeyCmdSetRulesCur    Key = "cmd.setrules.current"
	KeyCmdSetRulesTooLng Key = "cmd.setrules.too_long"
	KeyCmdSetRulesClr    Key = "cmd.setrules.cleared"
	KeyCmdSetRulesSet     Key = "cmd.setrules.updated"
	KeyCmdSetLogCurrent   Key = "cmd.setlog.current"
	KeyCmdSetLogUsage     Key = "cmd.setlog.usage"
	KeyCmdSetLogCleared   Key = "cmd.setlog.cleared"
	KeyCmdSetLogUpdated   Key = "cmd.setlog.updated"
	KeyCmdSetLogNotFound  Key = "cmd.setlog.not_found"
	KeyCmdSetLogBadType   Key = "cmd.setlog.bad_type"
	KeyCmdSetLogSameChat  Key = "cmd.setlog.same_chat"
	KeyCmdSetLogNotAdmin  Key = "cmd.setlog.not_admin"
	KeyCmdSetLogAnonAdmin Key = "cmd.setlog.anon_admin"
	KeyCmdSetLogSendFail  Key = "cmd.setlog.send_fail"

	// Reports
	KeyReportEvalTitle    Key = "report.eval.title"
	KeyReportEvalUser     Key = "report.eval.user"
	KeyReportEvalUsername Key = "report.eval.username"
	KeyReportEvalBio          Key = "report.eval.bio"
	KeyReportEvalPersonalChat Key = "report.eval.personal_chat"
	KeyReportEvalAudios       Key = "report.eval.audios"
	KeyReportEvalGifts        Key = "report.eval.gifts"
	KeyReportEvalAvatar       Key = "report.eval.avatar"
	KeyReportEvalAvatarIn Key = "report.eval.avatar_sent"
	KeyReportEvalVerdict  Key = "report.eval.verdict"
	KeyReportEvalComp     Key = "report.eval.composite"
	KeyReportEvalCustomR  Key = "report.eval.custom_rules"
	KeyReportEvalSpam     Key = "report.eval.spam"
	KeyReportEvalBot      Key = "report.eval.bot"
	KeyReportEvalLangMat  Key = "report.eval.lang_match"
	KeyReportEvalLangDet  Key = "report.eval.lang_detected"
	KeyReportEvalAuth     Key = "report.eval.auth"
	KeyReportEvalAvatarR  Key = "report.eval.avatar_risk"
	KeyReportEvalOverall  Key = "report.eval.overall"
	KeyReportEvalReasons  Key = "report.eval.reasons"
	KeyReportEvalLive     Key = "report.eval.source_live"
	KeyReportEvalCached   Key = "report.eval.source_cached"
	KeyReportEvalMeta     Key = "report.eval.meta"

	KeyReportStatusTitle        Key = "report.status.title"
	KeyReportStatusTitleChannel Key = "report.status.title.channel"
	KeyReportStatusTitleLine    Key = "report.status.title_line"
	KeyReportStatusChatID       Key = "report.status.chat_id"
	KeyReportStatusChannelID    Key = "report.status.channel_id"
	KeyReportStatusMode         Key = "report.status.mode"
	KeyReportStatusForceCaptcha Key = "report.status.force_captcha"
	KeyReportStatusChallengeTTL Key = "report.status.challenge_ttl"
	KeyReportStatusRateLimit    Key = "report.status.rate_limit"
	KeyReportStatusAuditLog     Key = "report.status.audit_log"
	KeyReportStatusBotLn        Key = "report.status.bot_lang"
	KeyReportStatusUsrLn  Key = "report.status.user_langs"
	KeyReportStatusCache          Key = "report.status.cache"
	KeyReportStatusPend           Key = "report.status.pending"
	KeyReportStatusPendWebCaptcha Key = "report.status.pending.web_captcha"
	KeyReportStatusPolicy         Key = "report.status.policies"
	KeyReportStatusFailA  Key = "report.status.fail_action"
	KeyReportStatusThresh Key = "report.status.thresholds"
	KeyReportStatusRules  Key = "report.status.rules"
	KeyReportStatus24h    Key = "report.status.stats_24h"
	KeyReportStatusTotal  Key = "report.status.stats_total"
	KeyReportStatusHit    Key = "report.status.cache_hit"

	// Menu texts & buttons
	KeyMenuHomeText             Key = "menu.home.text"
	KeyMenuHomeTextChannel      Key = "menu.home.text.channel"
	KeyMenuHomeTitleLine        Key = "menu.home.title_line"
	KeyMenuHomeDMHint           Key = "menu.home.dm_hint"
	KeyMenuHomeForceCaptchaLine Key = "menu.home.force_captcha_line"
	KeyMenuHomeChallengeTTLLine Key = "menu.home.challenge_ttl_line"
	KeyMenuHomeRateLimitLine    Key = "menu.home.rate_limit_line"
	KeyMenuBtnMode              Key = "menu.btn.mode"
	KeyMenuBtnThresh            Key = "menu.btn.thresh"
	KeyMenuBtnDims              Key = "menu.btn.dims"
	KeyMenuBtnAct               Key = "menu.btn.act"
	KeyMenuBtnLang              Key = "menu.btn.lang"
	KeyMenuBtnCache             Key = "menu.btn.cache"
	KeyMenuBtnChallengeTTL      Key = "menu.btn.challenge_ttl"
	KeyMenuBtnRateLimit         Key = "menu.btn.rate_limit"
	KeyMenuBtnBotLang           Key = "menu.btn.bot_lang"
	KeyMenuBtnDM                Key = "menu.btn.dm"
	KeyMenuBtnDisconnect        Key = "menu.btn.disconnect"

	KeyMenuModeText            Key = "menu.mode.text"
	KeyMenuModeTextChannel     Key = "menu.mode.text.channel"
	KeyMenuModeForceCaptchaLn  Key = "menu.mode.force_captcha_line"
	KeyMenuModeBtnOff          Key = "menu.mode.btn_off"
	KeyMenuModeBtnJR           Key = "menu.mode.btn_jr"
	KeyMenuModeBtnPJ           Key = "menu.mode.btn_pj"
	KeyMenuModeBtnForceCaptcha Key = "menu.mode.btn_force_captcha"
	KeyMenuThreshText     Key = "menu.thresh.text"
	KeyMenuPresetRelaxed  Key = "menu.preset.relaxed"
	KeyMenuPresetBalanced Key = "menu.preset.balanced"
	KeyMenuPresetStrict   Key = "menu.preset.strict"
	KeyMenuBtnSpamMinus   Key = "menu.btn.spam_minus"
	KeyMenuBtnSpamPlus    Key = "menu.btn.spam_plus"
	KeyMenuBtnBotMinus    Key = "menu.btn.bot_minus"
	KeyMenuBtnBotPlus     Key = "menu.btn.bot_plus"
	KeyMenuBtnCompMinus   Key = "menu.btn.comp_minus"
	KeyMenuBtnCompPlus    Key = "menu.btn.comp_plus"
	KeyMenuBtnBorderMinus Key = "menu.btn.border_minus"
	KeyMenuBtnBorderPlus  Key = "menu.btn.border_plus"
	KeyMenuBtnLangMinus   Key = "menu.btn.lang_minus"
	KeyMenuBtnLangPlus    Key = "menu.btn.lang_plus"

	KeyMenuDimsText    Key = "menu.dims.text"
	KeyMenuDimSpam     Key = "menu.dims.spam"
	KeyMenuDimBot      Key = "menu.dims.bot"
	KeyMenuDimLang     Key = "menu.dims.lang"
	KeyMenuDimAuth     Key = "menu.dims.auth"
	KeyMenuDimAvatar   Key = "menu.dims.avatar"
	KeyMenuActText               Key = "menu.act.text"
	KeyMenuActTextChannel        Key = "menu.act.text.channel"
	KeyMenuActNotePending        Key = "menu.act.note_pending"
	KeyMenuActNoteWebCaptcha     Key = "menu.act.note_web_captcha"
	KeyMenuActFailKick           Key = "menu.act.fail_kick"
	KeyMenuActFailBan            Key = "menu.act.fail_ban"
	KeyMenuActFailMute           Key = "menu.act.fail_mute"
	KeyMenuActBPend              Key = "menu.act.b_pending"
	KeyMenuActBPendWebCaptcha    Key = "menu.act.b_pending.web_captcha"
	KeyMenuActBRej               Key = "menu.act.b_reject"
	KeyMenuActBApp               Key = "menu.act.b_approve"
	KeyMenuActEPend              Key = "menu.act.e_pending"
	KeyMenuActEPendWebCaptcha    Key = "menu.act.e_pending.web_captcha"
	KeyMenuActEOpen              Key = "menu.act.e_open"
	KeyMenuActEClose             Key = "menu.act.e_close"
	KeyMenuLangText    Key = "menu.lang.text"
	KeyMenuLangOffHint Key = "menu.lang.off_hint"
	KeyMenuCacheText   Key = "menu.cache.text"
	KeyMenuBtnLangClr  Key = "menu.btn.lang_clear"
	KeyMenuBtnCacheOn  Key = "menu.btn.cache_toggle"
	KeyMenuBtnCacheTTL Key = "menu.btn.cache_ttl"
	KeyMenuBtnCacheClr Key = "menu.btn.cache_clear"
	KeyMenuTTLText         Key = "menu.ttl.text"
	KeyMenuBtnTTLReset     Key = "menu.btn.ttl_reset"
	KeyMenuRLText          Key = "menu.rl.text"
	KeyMenuRLGlobalOffHint Key = "menu.rl.global_off_hint"
	KeyMenuRLBtnOn         Key = "menu.rl.btn_on"
	KeyMenuRLBtnOff        Key = "menu.rl.btn_off"
	KeyMenuBLangText       Key = "menu.blang.text"
	KeyMenuSLangText   Key = "menu.slang.text"
	KeyMenuBLangAuto   Key = "menu.blang.auto"

	// Callback toasts
	KeyToastModeOff           Key = "toast.mode.off"
	KeyToastModeJR            Key = "toast.mode.jr"
	KeyToastModePJ            Key = "toast.mode.pj"
	KeyToastChannelNoPostJoin Key = "toast.mode.channel_no_post_join"
	KeyToastDisconnected      Key = "toast.conn.disconnected"
	KeyToastForceCaptchaOn  Key = "toast.mode.force_captcha_on"
	KeyToastForceCaptchaOff Key = "toast.mode.force_captcha_off"
	KeyToastPresetRelaxed Key = "toast.preset.relaxed"
	KeyToastPresetBal     Key = "toast.preset.balanced"
	KeyToastPresetStrict  Key = "toast.preset.strict"
	KeyToastThreshSpam    Key = "toast.thresh.spam"
	KeyToastThreshBot     Key = "toast.thresh.bot"
	KeyToastThreshComp    Key = "toast.thresh.comp"
	KeyToastThreshBorder  Key = "toast.thresh.border"
	KeyToastThreshLang    Key = "toast.thresh.lang"
	KeyToastDimSpam       Key = "toast.dim.spam"
	KeyToastDimBot        Key = "toast.dim.bot"
	KeyToastDimLang       Key = "toast.dim.lang"
	KeyToastDimAuth       Key = "toast.dim.auth"
	KeyToastDimAvatar     Key = "toast.dim.avatar"
	KeyToastFailAction    Key = "toast.act.fail"
	KeyToastBorderline    Key = "toast.act.borderline"
	KeyToastErrorPolicy   Key = "toast.act.error"
	KeyToastLangAdded     Key = "toast.lc.lang_added"
	KeyToastLangRemoved   Key = "toast.lc.lang_removed"
	KeyToastLangInvalid   Key = "toast.lc.lang_invalid"
	KeyToastLangUnlimited Key = "toast.lc.lang_unlimited"
	KeyToastCacheToggled  Key = "toast.lc.cache_toggled"
	KeyToastCacheTTL      Key = "toast.lc.cache_ttl"
	KeyToastCacheCleared  Key = "toast.lc.cache_cleared"
	KeyToastCacheDisabled     Key = "toast.lc.cache_disabled"
	KeyToastChallengeTTL      Key = "toast.ttl.set"
	KeyToastChallengeTTLReset Key = "toast.ttl.reset"
	KeyToastRateLimitOn       Key = "toast.rl.on"
	KeyToastRateLimitOff      Key = "toast.rl.off"
	KeyToastBotLangSet        Key = "toast.blang.set"

	// Web Captcha fallback prompts & results
	KeyPostJoinVerifying           Key = "post_join.verifying"
	KeyPostJoinPendingNotice       Key = "post_join.pending_notice"
	KeyPostJoinBtnAdminApprove     Key = "post_join.btn.admin_approve"
	KeyPostJoinBtnAdminReject      Key = "post_join.btn.admin_reject"
	KeyPostJoinToastApproved       Key = "post_join.toast.approved"
	KeyPostJoinToastRejected       Key = "post_join.toast.rejected"
	KeyPostJoinToastAlreadyHandled Key = "post_join.toast.already_handled"
	KeyPostJoinToastUserLeft       Key = "post_join.toast.user_left"
	KeyPostJoinToastActionFailed   Key = "post_join.toast.action_failed"
	KeyFallbackDMJoinPrompt        Key = "fallback.dm.join_prompt"
	KeyFallbackDMJoinPromptChannel Key = "fallback.dm.join_prompt.channel"
	KeyFallbackGroupPostJoinPrompt Key = "fallback.group.post_join_prompt"
	KeyFallbackBtnVerify           Key = "fallback.btn.verify"
	KeyFallbackDMApproved          Key = "fallback.dm.approved"
	KeyFallbackDMApprovedChannel   Key = "fallback.dm.approved.channel"
	KeyFallbackDMExpired           Key = "fallback.dm.expired"
	KeyFallbackDMExpiredChannel    Key = "fallback.dm.expired.channel"
	KeyFallbackDMRejected          Key = "fallback.dm.rejected"
	KeyFallbackDMRejectedChannel   Key = "fallback.dm.rejected.channel"
	KeyFallbackDMClosed            Key = "fallback.dm.closed"
	KeyFallbackDMClosedChannel     Key = "fallback.dm.closed.channel"

	// Audit log channel notices & push messages
	KeyAuditLogBoundNotice   Key = "audit.notice.bound"
	KeyAuditLogUnboundNotice Key = "audit.notice.unbound"

	KeyAuditTitleApproved        Key = "audit.title.approved"
	KeyAuditTitleRejected        Key = "audit.title.rejected"
	KeyAuditTitleBorderline      Key = "audit.title.borderline"
	KeyAuditTitleError           Key = "audit.title.error"
	KeyAuditTitleCaptchaApproved Key = "audit.title.captcha_approved"
	KeyAuditTitleCaptchaRejected Key = "audit.title.captcha_rejected"
	KeyAuditTitleTimeout         Key = "audit.title.timeout"
	KeyAuditTitleUserLeft        Key = "audit.title.user_left"
	KeyAuditTitleRateLimit       Key = "audit.title.rate_limit"
	KeyAuditTitleAdminManual     Key = "audit.title.admin_manual"

	KeyAuditFieldActor          Key = "audit.field.actor"
	KeyAuditFieldUser           Key = "audit.field.user"
	KeyAuditFieldTargetUser     Key = "audit.field.target_user"
	KeyAuditFieldAction         Key = "audit.field.action"
	KeyAuditFieldReason         Key = "audit.field.reason"
	KeyAuditFieldEventID        Key = "audit.field.event_id"
	KeyAuditReasonSep           Key = "audit.reason.sep"
	KeyAuditReasonContentBlock  Key = "audit.reason.content_blocked"
	KeyAuditReasonCustomRules   Key = "audit.reason.custom_rules"
	KeyAuditReasonSpam          Key = "audit.reason.spam"
	KeyAuditReasonSpamThr       Key = "audit.reason.spam_thr"
	KeyAuditReasonBot           Key = "audit.reason.bot"
	KeyAuditReasonBotThr        Key = "audit.reason.bot_thr"
	KeyAuditReasonLangFull      Key = "audit.reason.lang_full"
	KeyAuditReasonLangDetected  Key = "audit.reason.lang_detected"
	KeyAuditReasonLang          Key = "audit.reason.lang"
	KeyAuditReasonAvatarHigh    Key = "audit.reason.avatar_high"
	KeyAuditReasonAvatarElev    Key = "audit.reason.avatar_elevated"
	KeyAuditReasonComposite     Key = "audit.reason.composite"
	KeyAuditReasonCompositeThr  Key = "audit.reason.composite_thr"
	KeyAuditReasonBorderline    Key = "audit.reason.borderline"
	KeyAuditReasonSuspicious    Key = "audit.reason.suspicious"
	KeyAuditReasonBorderPolicy  Key = "audit.reason.borderline_policy"
	KeyAuditReasonTimeout       Key = "audit.reason.timeout"
	KeyAuditReasonAPIError      Key = "audit.reason.api_error"
	KeyAuditSuffixCached        Key = "audit.suffix.cached"
	KeyAuditSuffixFailed        Key = "audit.suffix.failed"
	KeyAuditSuffixContentBlock  Key = "audit.suffix.content_blocked"
	KeyAuditScoreComposite      Key = "audit.score.composite"
	KeyAuditScoreSpam           Key = "audit.score.spam"
	KeyAuditScoreBot            Key = "audit.score.bot"
	KeyAuditScoreLang           Key = "audit.score.lang"
	KeyAuditScoreLangWithDetect Key = "audit.score.lang_detect"
	KeyAuditScoreAuth           Key = "audit.score.auth"
	KeyAuditScoreAvatar         Key = "audit.score.avatar"
	KeyAuditScoreCustomRules    Key = "audit.score.custom_rules"

	KeyAuditActApproveJR         Key = "audit.act.approve_jr"
	KeyAuditActDeclineJR         Key = "audit.act.decline_jr"
	KeyAuditActDeclineBanJR      Key = "audit.act.decline_ban_jr"
	KeyAuditActUnrestrict        Key = "audit.act.unrestrict"
	KeyAuditActKick              Key = "audit.act.kick"
	KeyAuditActBan               Key = "audit.act.ban"
	KeyAuditActMute              Key = "audit.act.mute"
	KeyAuditActWebCaptcha        Key = "audit.act.web_captcha"
	KeyAuditActKeepPending       Key = "audit.act.keep_pending"
	KeyAuditActKeepPendingMuted  Key = "audit.act.keep_pending_muted"
	KeyAuditActFailOpenApprove   Key = "audit.act.fail_open_approve"
	KeyAuditActFailClosedDecline Key = "audit.act.fail_closed_decline"
	KeyAuditActFailOpenUnrest    Key = "audit.act.fail_open_unrestrict"
	KeyAuditActFailClosedKick    Key = "audit.act.fail_closed_kick"
	KeyAuditActFailClosedBan     Key = "audit.act.fail_closed_ban"
	KeyAuditActFailClosedMute    Key = "audit.act.fail_closed_mute"
	KeyAuditActTimeoutDecline    Key = "audit.act.timeout_decline"
	KeyAuditActTimeoutKick       Key = "audit.act.timeout_kick"
	KeyAuditActTimeoutKeep       Key = "audit.act.timeout_keep_pending"
	KeyAuditActTempBan           Key = "audit.act.temp_ban"
	KeyAuditActTempBanDur        Key = "audit.act.temp_ban_dur"
	KeyAuditActRLDecline         Key = "audit.act.rl_decline"
	KeyAuditActRLKick            Key = "audit.act.rl_kick"
	KeyAuditActRLBlock           Key = "audit.act.rl_block"
	KeyAuditActAICapCaptcha      Key = "audit.act.ai_cap_captcha"
	KeyAuditActAICapDecline      Key = "audit.act.ai_cap_decline"
	KeyAuditActAICapKick         Key = "audit.act.ai_cap_kick"
	KeyAuditActAdminApprove      Key = "audit.act.admin_approve"
	KeyAuditActAdminReject       Key = "audit.act.admin_reject"
	KeyAuditActAdminUnrestrict   Key = "audit.act.admin_unrestrict"
	KeyAuditActAdminKick         Key = "audit.act.admin_kick"
	KeyAuditActAdminBan          Key = "audit.act.admin_ban"
	KeyAuditActAdminMute         Key = "audit.act.admin_mute"
	KeyAuditActAdminInviteBypass Key = "audit.act.admin_invite_bypass"
	KeyAuditActUserLeft          Key = "audit.act.user_left"
	KeyAuditActAlreadyHandled    Key = "audit.act.already_handled"
)

var catalogs = map[Locale]map[Key]string{
	LocaleZhHans: catalogZhHans,
	LocaleZhHant: catalogZhHant,
	LocaleEN:     catalogEN,
}

var langDisplayNames = map[Locale]map[string]string{
	LocaleZhHans: {
		"zh": "中文", "en": "英文", "ja": "日语", "ko": "韩语", "ru": "俄语", "es": "西语",
		"fr": "法语", "de": "德语", "pt": "葡语", "ar": "阿语", "vi": "越语", "th": "泰语",
		"uk": "乌克兰语", "id": "印尼语", "it": "意大利语", "tr": "土耳其语", "nl": "荷兰语", "pl": "波兰语",
	},
	LocaleZhHant: {
		"zh": "中文", "en": "英文", "ja": "日語", "ko": "韓語", "ru": "俄語", "es": "西語",
		"fr": "法語", "de": "德語", "pt": "葡語", "ar": "阿語", "vi": "越語", "th": "泰語",
		"uk": "烏克蘭語", "id": "印尼語", "it": "義大利語", "tr": "土耳其語", "nl": "荷蘭語", "pl": "波蘭語",
	},
	LocaleEN: {
		"zh": "Chinese", "en": "English", "ja": "Japanese", "ko": "Korean", "ru": "Russian", "es": "Spanish",
		"fr": "French", "de": "German", "pt": "Portuguese", "ar": "Arabic", "vi": "Vietnamese", "th": "Thai",
		"uk": "Ukrainian", "id": "Indonesian", "it": "Italian", "tr": "Turkish", "nl": "Dutch", "pl": "Polish",
	},
}

// DetectLocale selects a Bot UI locale from Telegram's User.LanguageCode.
func DetectLocale(telegramLangCode string) Locale {
	s := strings.ToLower(strings.TrimSpace(telegramLangCode))
	s = strings.ReplaceAll(s, "_", "-")
	switch {
	case s == "zh-hant" || s == "zh-tw" || s == "zh-hk" || s == "zh-mo" ||
		s == "yue" || s == "zh-yue" || strings.HasPrefix(s, "zh-hant-"):
		return LocaleZhHant
	case s == "zh" || strings.HasPrefix(s, "zh-"):
		return LocaleZhHans
	default:
		return LocaleEN
	}
}

// ParseBotLanguageSetting parses an explicit /setlang or config value into one of:
// "auto", "zh-hans", "zh-hant", or "en".
func ParseBotLanguageSetting(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	switch s {
	case "auto", "default", "自动", "自動":
		return BotLangAuto, true
	case "zh-hans", "zh-cn", "zh-sg", "zh", "sc", "hans", "简中", "简体", "簡體", "简体中文", "簡體中文", "中文":
		return string(LocaleZhHans), true
	case "zh-hant", "zh-tw", "zh-hk", "zh-mo", "tc", "hant", "繁中", "繁体", "繁體", "繁體中文", "繁体中文":
		return string(LocaleZhHant), true
	case "en", "en-us", "en-gb", "english", "英文", "英语", "英語":
		return string(LocaleEN), true
	default:
		return "", false
	}
}

// ResolveLocale returns the effective UI locale given a chat override and Telegram user language_code.
func ResolveLocale(chatBotLang, telegramLangCode string) Locale {
	if setting, ok := ParseBotLanguageSetting(chatBotLang); ok && setting != BotLangAuto {
		return Locale(setting)
	}
	return DetectLocale(telegramLangCode)
}

// LocaleNativeName returns the endonym of a supported locale.
func LocaleNativeName(loc Locale) string {
	switch loc {
	case LocaleZhHans:
		return "简体中文"
	case LocaleZhHant:
		return "繁體中文"
	default:
		return "English"
	}
}

// LanguageDisplayName returns a localized display name for an ISO language code.
func LanguageDisplayName(loc Locale, code string) string {
	norm := strings.ToLower(strings.TrimSpace(code))
	switch norm {
	case "other":
		return T(loc, KeyLangOther)
	case "unknown":
		return T(loc, KeyLangUnknown)
	}
	if m, ok := langDisplayNames[loc]; ok {
		if label, found := m[norm]; found {
			return label
		}
	}
	if label, found := langDisplayNames[LocaleEN][norm]; found {
		return label
	}
	return norm
}

// LanguageLabel returns a plain localized language name without parenthetical code suffixes.
func LanguageLabel(loc Locale, code string) string {
	return LanguageDisplayName(loc, code)
}

// T renders a localized template for loc, falling back to English and then the key itself.
func T(loc Locale, key Key, args ...any) string {
	var tmpl string
	if m, ok := catalogs[loc]; ok {
		tmpl = m[key]
	}
	if tmpl == "" {
		tmpl = catalogs[LocaleEN][key]
	}
	if tmpl == "" {
		return string(key)
	}
	if len(args) == 0 {
		return tmpl
	}
	return fmt.Sprintf(tmpl, args...)
}
