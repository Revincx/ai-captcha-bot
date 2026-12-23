package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

const (
	defaultJoinServiceMsgWait = 800 * time.Millisecond
	joinServiceMsgTTL         = 10 * time.Minute
	postJoinCleanupWindowTTL  = 60 * time.Second
	lateJoinDateSkewSec       = 10
)

type chatUserKey struct {
	chatID int64
	userID int64
}

type joinServiceMsgEntry struct {
	messageID int
	expiresAt time.Time
	waitCh    chan struct{}
}

type inFlightPostJoinEntry struct {
	token        uint64
	joinDate     int64
	promptMsgID  int
	serviceMsgID int
	resolved     bool
	expiresAt    time.Time
}

type lateJoinCleanupEntry struct {
	joinRefUnix int64
	expiresAt   time.Time
}

// postJoinMsgTracker correlates incoming join service messages (new_chat_members) with
// chat_member join updates, tracks in-flight post_join verifications, and ensures
// residual join/leave service messages are cleaned up whenever verification ends without approval.
// Its zero value is ready for immediate use.
type postJoinMsgTracker struct {
	mu              sync.Mutex
	nextToken       uint64
	joins           map[chatUserKey]*joinServiceMsgEntry
	inFlight        map[chatUserKey]*inFlightPostJoinEntry
	lateJoinCleanup map[chatUserKey]lateJoinCleanupEntry
	rejected        map[chatUserKey]time.Time
	manualResolved  map[chatUserKey]time.Time
}

func (t *postJoinMsgTracker) BeginInFlight(chatID, userID int64, joinDate int64) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.inFlight == nil {
		t.inFlight = make(map[chatUserKey]*inFlightPostJoinEntry)
	}
	now := time.Now()
	if len(t.inFlight) > 256 {
		for k, e := range t.inFlight {
			if now.After(e.expiresAt) {
				delete(t.inFlight, k)
			}
		}
	}
	t.nextToken++
	token := t.nextToken
	key := chatUserKey{chatID: chatID, userID: userID}
	if prev, ok := t.lateJoinCleanup[key]; ok {
		if joinDate > 0 && prev.joinRefUnix > 0 && joinDate > prev.joinRefUnix {
			delete(t.lateJoinCleanup, key)
		}
	}
	t.inFlight[key] = &inFlightPostJoinEntry{
		token:     token,
		joinDate:  joinDate,
		expiresAt: now.Add(joinServiceMsgTTL),
	}
	return token
}

func (t *postJoinMsgTracker) EndInFlight(chatID, userID int64, token uint64) {
	if token == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	if cur, ok := t.inFlight[key]; ok && cur.token == token {
		delete(t.inFlight, key)
	}
}

func (t *postJoinMsgTracker) SetInFlightServiceMsg(chatID, userID int64, token uint64, serviceMsgID int) {
	if token == 0 || serviceMsgID <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	if cur, ok := t.inFlight[key]; ok && cur.token == token {
		cur.serviceMsgID = serviceMsgID
	}
}

// SetInFlightPrompt records promptMsgID for the active in-flight verification.
// Returns true if the verification was already resolved externally (e.g. admin action or user departure).
func (t *postJoinMsgTracker) SetInFlightPrompt(chatID, userID int64, token uint64, promptMsgID int) (alreadyResolved bool) {
	if token == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	cur, ok := t.inFlight[key]
	if !ok || cur.token != token {
		return false
	}
	if cur.resolved {
		return true
	}
	if promptMsgID > 0 {
		cur.promptMsgID = promptMsgID
	}
	return false
}

func (t *postJoinMsgTracker) HasActiveInFlight(chatID, userID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	cur, ok := t.inFlight[key]
	return ok && !cur.resolved && time.Now().Before(cur.expiresAt)
}

// ResolveInFlight marks an active in-flight verification as externally resolved and returns
// its tracked prompt/service message IDs so callers can clean them up immediately.
func (t *postJoinMsgTracker) ResolveInFlight(chatID, userID int64) (promptMsgID, serviceMsgID int, joinDate int64, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	cur, found := t.inFlight[key]
	now := time.Now()
	if !found || cur.resolved || now.After(cur.expiresAt) {
		return 0, 0, 0, false
	}
	cur.resolved = true
	if t.manualResolved == nil {
		t.manualResolved = make(map[chatUserKey]time.Time)
	}
	t.manualResolved[key] = now.Add(joinServiceMsgTTL)

	serviceMsgID = cur.serviceMsgID
	cur.serviceMsgID = 0
	if serviceMsgID <= 0 {
		if entry, jOK := t.joins[key]; jOK && entry.messageID > 0 {
			if now.Before(entry.expiresAt) {
				serviceMsgID = entry.messageID
			}
			delete(t.joins, key)
		}
	}
	promptMsgID = cur.promptMsgID
	cur.promptMsgID = 0
	return promptMsgID, serviceMsgID, cur.joinDate, true
}

func (t *postJoinMsgTracker) RecordJoin(chatID, userID int64, msgID int) {
	_ = t.RecordOrDeleteLateJoin(chatID, userID, msgID, 0)
}

func lateJoinMatches(entry lateJoinCleanupEntry, msgDate int64, now time.Time) bool {
	if !now.Before(entry.expiresAt) {
		return false
	}
	if msgDate == 0 || entry.joinRefUnix == 0 {
		return true
	}
	return msgDate <= entry.joinRefUnix+lateJoinDateSkewSec
}

// RecordOrDeleteLateJoin records an incoming new_chat_members service message.
// If the user's post_join verification already ended without approval before the join service
// message arrived, it consumes the pending cleanup expectation and returns deleteNow=true.
func (t *postJoinMsgTracker) RecordOrDeleteLateJoin(chatID, userID int64, msgID int, msgDate int64) (deleteNow bool) {
	if msgID <= 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	key := chatUserKey{chatID: chatID, userID: userID}

	if pendingDel, ok := t.lateJoinCleanup[key]; ok {
		if lateJoinMatches(pendingDel, msgDate, now) {
			delete(t.lateJoinCleanup, key)
			return true
		}
		if !now.Before(pendingDel.expiresAt) {
			delete(t.lateJoinCleanup, key)
		}
	}

	if inf, ok := t.inFlight[key]; ok && !inf.resolved && now.Before(inf.expiresAt) && inf.serviceMsgID == 0 {
		inf.serviceMsgID = msgID
	}

	if t.joins == nil {
		t.joins = make(map[chatUserKey]*joinServiceMsgEntry)
	}
	if len(t.joins) > 256 {
		for k, e := range t.joins {
			if e.waitCh == nil && now.After(e.expiresAt) {
				delete(t.joins, k)
			}
		}
	}
	if existing, ok := t.joins[key]; ok && existing.waitCh != nil && existing.messageID == 0 {
		existing.messageID = msgID
		existing.expiresAt = now.Add(joinServiceMsgTTL)
		close(existing.waitCh)
		existing.waitCh = nil
		return false
	}
	t.joins[key] = &joinServiceMsgEntry{
		messageID: msgID,
		expiresAt: now.Add(joinServiceMsgTTL),
	}
	return false
}

func (t *postJoinMsgTracker) ConsumeLateJoinDelete(chatID, userID int64, msgDate int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	key := chatUserKey{chatID: chatID, userID: userID}
	pendingDel, ok := t.lateJoinCleanup[key]
	if !ok {
		return false
	}
	if lateJoinMatches(pendingDel, msgDate, now) {
		delete(t.lateJoinCleanup, key)
		delete(t.joins, key)
		return true
	}
	if !now.Before(pendingDel.expiresAt) {
		delete(t.lateJoinCleanup, key)
	}
	return false
}

func (t *postJoinMsgTracker) PeekJoin(chatID, userID int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	key := chatUserKey{chatID: chatID, userID: userID}
	if entry, ok := t.joins[key]; ok && entry.messageID > 0 && now.Before(entry.expiresAt) {
		return entry.messageID
	}
	if inf, ok := t.inFlight[key]; ok && inf.serviceMsgID > 0 && now.Before(inf.expiresAt) {
		return inf.serviceMsgID
	}
	return 0
}

func (t *postJoinMsgTracker) WaitJoin(ctx context.Context, chatID, userID int64, timeout time.Duration) int {
	key := chatUserKey{chatID: chatID, userID: userID}
	now := time.Now()

	t.mu.Lock()
	if entry, ok := t.joins[key]; ok && entry.messageID > 0 {
		msgID := entry.messageID
		delete(t.joins, key)
		t.mu.Unlock()
		if now.Before(entry.expiresAt) {
			return msgID
		}
		return 0
	}
	if timeout <= 0 {
		t.mu.Unlock()
		return 0
	}
	if t.joins == nil {
		t.joins = make(map[chatUserKey]*joinServiceMsgEntry)
	}
	ch := make(chan struct{})
	entry := &joinServiceMsgEntry{
		expiresAt: now.Add(joinServiceMsgTTL),
		waitCh:    ch,
	}
	t.joins[key] = entry
	t.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
	}

	t.mu.Lock()
	msgID := entry.messageID
	if cur, ok := t.joins[key]; ok && cur == entry {
		delete(t.joins, key)
	}
	t.mu.Unlock()
	return msgID
}

func (t *postJoinMsgTracker) ConsumeJoin(chatID, userID int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	key := chatUserKey{chatID: chatID, userID: userID}
	if entry, ok := t.joins[key]; ok && entry.messageID > 0 {
		msgID := entry.messageID
		delete(t.joins, key)
		if now.Before(entry.expiresAt) {
			return msgID
		}
	}
	if inf, ok := t.inFlight[key]; ok && inf.serviceMsgID > 0 && now.Before(inf.expiresAt) {
		msgID := inf.serviceMsgID
		inf.serviceMsgID = 0
		return msgID
	}
	return 0
}

// ConsumeJoinOrExpectLateDelete atomically returns any tracked join service message ID,
// or—if the join service message has not arrived yet—arms late-arrival deletion so
// RecordOrDeleteLateJoin deletes it immediately upon arrival.
func (t *postJoinMsgTracker) ConsumeJoinOrExpectLateDelete(chatID, userID int64, joinRefUnix int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	key := chatUserKey{chatID: chatID, userID: userID}
	if entry, ok := t.joins[key]; ok && entry.messageID > 0 {
		msgID := entry.messageID
		delete(t.joins, key)
		if now.Before(entry.expiresAt) {
			return msgID
		}
	}
	if inf, ok := t.inFlight[key]; ok && inf.serviceMsgID > 0 && now.Before(inf.expiresAt) {
		msgID := inf.serviceMsgID
		inf.serviceMsgID = 0
		return msgID
	}
	if t.lateJoinCleanup == nil {
		t.lateJoinCleanup = make(map[chatUserKey]lateJoinCleanupEntry)
	}
	if len(t.lateJoinCleanup) > 256 {
		for k, e := range t.lateJoinCleanup {
			if now.After(e.expiresAt) {
				delete(t.lateJoinCleanup, k)
			}
		}
	}
	t.lateJoinCleanup[key] = lateJoinCleanupEntry{
		joinRefUnix: joinRefUnix,
		expiresAt:   now.Add(postJoinCleanupWindowTTL),
	}
	return 0
}

func (t *postJoinMsgTracker) RecordRejection(chatID, userID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rejected == nil {
		t.rejected = make(map[chatUserKey]time.Time)
	}
	now := time.Now()
	if len(t.rejected) > 256 {
		for k, exp := range t.rejected {
			if now.After(exp) {
				delete(t.rejected, k)
			}
		}
	}
	t.rejected[chatUserKey{chatID: chatID, userID: userID}] = now.Add(postJoinCleanupWindowTTL)
}

func (t *postJoinMsgTracker) ConsumeRejection(chatID, userID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	exp, ok := t.rejected[key]
	if !ok {
		return false
	}
	delete(t.rejected, key)
	return time.Now().Before(exp)
}

func (t *postJoinMsgTracker) ClearOnApproval(chatID, userID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	delete(t.joins, key)
	delete(t.lateJoinCleanup, key)
	delete(t.rejected, key)
}

func (t *postJoinMsgTracker) RecordManualResolution(chatID, userID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.manualResolved == nil {
		t.manualResolved = make(map[chatUserKey]time.Time)
	}
	now := time.Now()
	if len(t.manualResolved) > 256 {
		for k, exp := range t.manualResolved {
			if now.After(exp) {
				delete(t.manualResolved, k)
			}
		}
	}
	t.manualResolved[chatUserKey{chatID: chatID, userID: userID}] = now.Add(joinServiceMsgTTL)
}

func (t *postJoinMsgTracker) ConsumeManualResolution(chatID, userID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := chatUserKey{chatID: chatID, userID: userID}
	exp, ok := t.manualResolved[key]
	if !ok {
		return false
	}
	delete(t.manualResolved, key)
	return time.Now().Before(exp)
}

// encodePostJoinAdminCB formats a compact callback data string strictly <= 64 bytes:
// pj:<a|r>:<chatID>:<userID>.
func encodePostJoinAdminCB(approve bool, chatID, userID int64) string {
	op := "r"
	if approve {
		op = "a"
	}
	return fmt.Sprintf("pj:%s:%d:%d", op, chatID, userID)
}

func parsePostJoinAdminCB(data string) (approve bool, chatID, userID int64, ok bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 4 || parts[0] != "pj" {
		return false, 0, 0, false
	}
	switch parts[1] {
	case "a":
		approve = true
	case "r":
		approve = false
	default:
		return false, 0, 0, false
	}
	cid, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return false, 0, 0, false
	}
	uid, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || uid <= 0 {
		return false, 0, 0, false
	}
	return approve, cid, uid, true
}

func postJoinAdminActionRow(loc i18n.Locale, chatID, userID int64) []telego.InlineKeyboardButton {
	return tu.InlineKeyboardRow(
		tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyPostJoinBtnAdminApprove)).WithCallbackData(encodePostJoinAdminCB(true, chatID, userID)),
		tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyPostJoinBtnAdminReject)).WithCallbackData(encodePostJoinAdminCB(false, chatID, userID)),
	)
}

func postJoinAdminKeyboard(loc i18n.Locale, chatID, userID int64) *telego.InlineKeyboardMarkup {
	return tu.InlineKeyboard(postJoinAdminActionRow(loc, chatID, userID))
}

func (s *Service) handlePostJoinAdminCallback(ctx *th.Context, query telego.CallbackQuery) error {
	approve, chatID, targetUserID, ok := parsePostJoinAdminCB(query.Data)
	if !ok {
		loc := i18n.DetectLocale(query.From.LanguageCode)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonInvalidOp)))
		return nil
	}
	msg := query.Message.Message()
	if msg != nil && msg.Chat.ID != chatID {
		loc := i18n.DetectLocale(query.From.LanguageCode)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonInvalidOp)))
		return nil
	}
	if !s.isGroupAdmin(ctx, chatID, query.From.ID, 0) {
		loc := s.resolvePrivateOrChatLocale(ctx, chatID, &query.From)
		s.logger.WarnContext(ctx, "unauthorized post_join admin callback rejected",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"target_user_id", targetUserID,
			"approve", approve,
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyAuthAdminOnlyCB)).WithShowAlert())
		return nil
	}

	groupCfg, err := s.getGroupConfig(ctx, chatID)
	if err != nil {
		loc := i18n.DetectLocale(query.From.LanguageCode)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonReadErr)).WithShowAlert())
		return nil
	}
	loc := s.resolveLocale(groupCfg, &query.From)

	promptMsgID := 0
	if msg != nil {
		promptMsgID = msg.MessageID
	}

	pendingID := makePendingID(chatID, targetUserID, domain.ModePostJoin)
	unlock := s.lockPending(pendingID)
	defer unlock()

	pending, found, err := s.store.Pending.GetActive(ctx, chatID, targetUserID)
	if err != nil {
		s.logger.WarnContext(ctx, "load active pending for post_join admin callback failed",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"target_user_id", targetUserID,
			"err", err,
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonReadErr)).WithShowAlert())
		return nil
	}

	if found && pending.Mode == domain.ModePostJoin {
		if pending.MessageID <= 0 && promptMsgID > 0 {
			pending.MessageID = promptMsgID
		}
		if member, ok := s.getChatMemberBestEffort(ctx, chatID, targetUserID); ok {
			targetU := member.MemberUser()
			if isUnrestrictedChatMember(member) {
				s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusApproved, string(domain.VerdictApprove), "admin_btn_already_approved", pending.ExternalRef, false, store.AuditEventAdminManual, &query.From, targetU.Username, userDisplayName(targetU), false)
				_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastAlreadyHandled)))
				return nil
			}
			if member.MemberStatus() == telego.MemberStatusBanned {
				s.joinMsgTracker.RecordRejection(chatID, targetUserID)
				s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusRejected, string(domain.VerdictReject), "admin_btn_already_banned", pending.ExternalRef, true, store.AuditEventAdminManual, &query.From, targetU.Username, userDisplayName(targetU), false)
				_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastAlreadyHandled)))
				return nil
			}
			if member.MemberStatus() == telego.MemberStatusLeft {
				s.joinMsgTracker.RecordRejection(chatID, targetUserID)
				s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusClosed, "closed", "admin_btn_user_left", pending.ExternalRef, true, store.AuditEventAdminManual, &query.From, targetU.Username, userDisplayName(targetU), false)
				_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastUserLeft)))
				return nil
			}
		}

		if approve {
			if err := s.restoreMemberPermissions(ctx, chatID, targetUserID); err != nil {
				s.logger.WarnContext(ctx, "admin button approve restoreMemberPermissions failed",
					"chat_id", chatID,
					"actor_id", query.From.ID,
					"target_user_id", targetUserID,
					"err", err,
				)
				_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastActionFailed)).WithShowAlert())
				return nil
			}
			s.rateLimiter.Reset(chatID, targetUserID)
			s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusApproved, string(domain.VerdictApprove), "admin_btn_approve", pending.ExternalRef, false, store.AuditEventAdminManual, &query.From, "", "", false)
			_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastApproved)))
			return nil
		}

		if groupCfg.FailAction != domain.FailActionMute {
			s.joinMsgTracker.RecordRejection(chatID, targetUserID)
		}
		act, err := s.applyPostJoinFailAction(ctx, chatID, targetUserID, groupCfg.FailAction)
		if err != nil {
			s.logger.WarnContext(ctx, "admin button reject applyPostJoinFailAction failed",
				"chat_id", chatID,
				"actor_id", query.From.ID,
				"target_user_id", targetUserID,
				"action", groupCfg.FailAction,
				"err", err,
			)
			_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastActionFailed)).WithShowAlert())
			return nil
		}
		if s.isRateLimitEnabled(groupCfg) {
			s.rateLimiter.RecordRejection(chatID, targetUserID)
		}
		s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusRejected, string(domain.VerdictReject), "admin_btn_"+act, pending.ExternalRef, true, store.AuditEventAdminManual, &query.From, "", "", false)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastRejected)))
		return nil
	}

	// No active pending record (e.g., clicked during in-flight AI evaluation or on a stale prompt).
	member, ok := s.getChatMemberBestEffort(ctx, chatID, targetUserID)
	if !ok {
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "stale_post_join_prompt")
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastAlreadyHandled)))
		return nil
	}
	if member.MemberStatus() == telego.MemberStatusLeft {
		inFlightPrompt, serviceMsgID, joinDate, _ := s.joinMsgTracker.ResolveInFlight(chatID, targetUserID)
		if promptMsgID <= 0 {
			promptMsgID = inFlightPrompt
		}
		s.joinMsgTracker.RecordRejection(chatID, targetUserID)
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, targetUserID, promptMsgID, serviceMsgID, joinDate)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastUserLeft)))
		return nil
	}
	if member.MemberStatus() == telego.MemberStatusBanned {
		inFlightPrompt, serviceMsgID, joinDate, _ := s.joinMsgTracker.ResolveInFlight(chatID, targetUserID)
		if promptMsgID <= 0 {
			promptMsgID = inFlightPrompt
		}
		s.joinMsgTracker.RecordRejection(chatID, targetUserID)
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, targetUserID, promptMsgID, serviceMsgID, joinDate)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastAlreadyHandled)))
		return nil
	}
	if isUnrestrictedChatMember(member) {
		s.joinMsgTracker.ClearOnApproval(chatID, targetUserID)
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "stale_post_join_prompt")
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastAlreadyHandled)))
		return nil
	}

	// User is currently restricted in the group (e.g., AI evaluation still in progress).
	targetU := member.MemberUser()
	if approve {
		if err := s.restoreMemberPermissions(ctx, chatID, targetUserID); err != nil {
			s.logger.WarnContext(ctx, "admin button approve (no pending) failed",
				"chat_id", chatID,
				"actor_id", query.From.ID,
				"target_user_id", targetUserID,
				"err", err,
			)
			_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastActionFailed)).WithShowAlert())
			return nil
		}
		s.rateLimiter.Reset(chatID, targetUserID)
		inFlightPrompt, _, _, resolved := s.joinMsgTracker.ResolveInFlight(chatID, targetUserID)
		if !resolved {
			s.joinMsgTracker.RecordManualResolution(chatID, targetUserID)
		}
		s.joinMsgTracker.ClearOnApproval(chatID, targetUserID)
		if promptMsgID <= 0 {
			promptMsgID = inFlightPrompt
		}
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType:     store.AuditEventAdminManual,
			ChatID:        chatID,
			UserID:        targetUserID,
			Username:      targetU.Username,
			ActorID:       query.From.ID,
			ActorUsername: query.From.Username,
			Mode:          domain.ModePostJoin,
			Verdict:       string(domain.VerdictApprove),
			Action:        "admin_btn_approve",
			CreatedAt:     time.Now().UTC(),
		}, auditEventMeta{
			UserDisplayName:  userDisplayName(targetU),
			ActorDisplayName: userDisplayName(query.From),
		})
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastApproved)))
		return nil
	}

	if groupCfg.FailAction != domain.FailActionMute {
		s.joinMsgTracker.RecordRejection(chatID, targetUserID)
	}
	act, err := s.applyPostJoinFailAction(ctx, chatID, targetUserID, groupCfg.FailAction)
	if err != nil {
		s.logger.WarnContext(ctx, "admin button reject (no pending) failed",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"target_user_id", targetUserID,
			"action", groupCfg.FailAction,
			"err", err,
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastActionFailed)).WithShowAlert())
		return nil
	}
	if s.isRateLimitEnabled(groupCfg) {
		s.rateLimiter.RecordRejection(chatID, targetUserID)
	}
	inFlightPrompt, serviceMsgID, joinDate, resolved := s.joinMsgTracker.ResolveInFlight(chatID, targetUserID)
	if !resolved {
		s.joinMsgTracker.RecordManualResolution(chatID, targetUserID)
	}
	if promptMsgID <= 0 {
		promptMsgID = inFlightPrompt
	}
	s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, targetUserID, promptMsgID, serviceMsgID, joinDate)
	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType:     store.AuditEventAdminManual,
		ChatID:        chatID,
		UserID:        targetUserID,
		Username:      targetU.Username,
		ActorID:       query.From.ID,
		ActorUsername: query.From.Username,
		Mode:          domain.ModePostJoin,
		Verdict:       string(domain.VerdictReject),
		Action:        "admin_btn_" + act,
		CreatedAt:     time.Now().UTC(),
	}, auditEventMeta{
		UserDisplayName:  userDisplayName(targetU),
		ActorDisplayName: userDisplayName(query.From),
	})
	_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyPostJoinToastRejected)))
	return nil
}

func isJoinServiceMessage(msg telego.Message) bool {
	return len(msg.NewChatMembers) > 0 || (msg.CommunityChatJoined != nil && msg.From != nil && msg.From.ID != 0)
}

func joinServiceMessageUsers(msg telego.Message) []telego.User {
	if len(msg.NewChatMembers) > 0 {
		if msg.CommunityChatJoined == nil || msg.From == nil || msg.From.ID == 0 {
			return msg.NewChatMembers
		}
		for _, m := range msg.NewChatMembers {
			if m.ID == msg.From.ID {
				return msg.NewChatMembers
			}
		}
		out := make([]telego.User, 0, len(msg.NewChatMembers)+1)
		out = append(out, msg.NewChatMembers...)
		out = append(out, *msg.From)
		return out
	}
	if msg.CommunityChatJoined != nil && msg.From != nil && msg.From.ID != 0 {
		return []telego.User{*msg.From}
	}
	return nil
}

func (s *Service) handleNewChatMembersMessage(ctx *th.Context, msg telego.Message) error {
	s.recordNewChatMembersMessageWithContext(ctx, msg)
	return nil
}

func (s *Service) recordNewChatMembersMessage(msg telego.Message) {
	s.recordNewChatMembersMessageWithContext(context.Background(), msg)
}

func (s *Service) recordNewChatMembersMessageWithContext(ctx context.Context, msg telego.Message) {
	members := joinServiceMessageUsers(msg)
	if msg.MessageID <= 0 || msg.Chat.Type == telego.ChatTypePrivate || msg.Chat.Type == telego.ChatTypeChannel || len(members) == 0 {
		return
	}
	deleted := false
	for _, member := range members {
		if member.ID == 0 || member.ID == s.botID || member.IsBot {
			continue
		}
		if s.joinMsgTracker.RecordOrDeleteLateJoin(msg.Chat.ID, member.ID, msg.MessageID, msg.Date) {
			if !deleted {
				s.deleteGroupMessage(ctx, msg.Chat.ID, msg.MessageID, "late_join_service_message")
				deleted = true
			}
			continue
		}
		if s.store != nil && s.store.Pending != nil {
			pendingID := makePendingID(msg.Chat.ID, member.ID, domain.ModePostJoin)
			unlock := s.lockPending(pendingID)
			updated, err := s.store.Pending.SetServiceMessageIDIfEmpty(ctx, pendingID, msg.MessageID)
			if err != nil {
				s.logger.DebugContext(ctx, "backfill post_join service_message_id failed",
					"chat_id", msg.Chat.ID,
					"user_id", member.ID,
					"message_id", msg.MessageID,
					"err", err,
				)
			} else if !updated && s.joinMsgTracker.ConsumeLateJoinDelete(msg.Chat.ID, member.ID, msg.Date) {
				if !deleted {
					s.deleteGroupMessage(ctx, msg.Chat.ID, msg.MessageID, "late_join_service_message")
					deleted = true
				}
			}
			unlock()
		}
	}
}

func (s *Service) handleLeftChatMemberMessage(ctx *th.Context, msg telego.Message) error {
	s.cleanupRejectedLeftChatMemberMessage(ctx, msg)
	return nil
}

func (s *Service) cleanupRejectedLeftChatMemberMessage(ctx context.Context, msg telego.Message) {
	if s.bot == nil || msg.MessageID <= 0 || msg.LeftChatMember == nil {
		return
	}
	leftUserID := msg.LeftChatMember.ID
	if leftUserID == 0 || leftUserID == s.botID || msg.LeftChatMember.IsBot {
		return
	}
	shouldDelete := s.joinMsgTracker.ConsumeRejection(msg.Chat.ID, leftUserID) ||
		s.joinMsgTracker.HasActiveInFlight(msg.Chat.ID, leftUserID)
	if !shouldDelete && s.store != nil && s.store.Pending != nil {
		if pending, found, err := s.store.Pending.GetActiveOrEvaluating(ctx, msg.Chat.ID, leftUserID); err == nil && found && pending.Mode == domain.ModePostJoin {
			shouldDelete = true
		}
	}
	if !shouldDelete {
		return
	}
	s.deleteGroupMessage(ctx, msg.Chat.ID, msg.MessageID, "left_chat_member_service_message")
}

func (s *Service) handleChatMember(ctx *th.Context, update telego.ChatMemberUpdated) error {
	s.reconcilePendingFromChatMember(ctx, update)
	return s.processPostJoinMember(ctx, update)
}

// reconcilePendingFromChatMember syncs manual administrator actions (or user departure)
// into active/evaluating pending_verifications so Web Captcha sessions immediately reflect
// the latest state and timeouts never undo an admin's manual decision.
func (s *Service) reconcilePendingFromChatMember(ctx context.Context, update telego.ChatMemberUpdated) {
	if s.store == nil || s.store.Pending == nil || update.NewChatMember == nil {
		return
	}
	user := update.NewChatMember.MemberUser()
	if user.ID == 0 || user.ID == s.botID || user.IsBot {
		return
	}
	// Never treat the bot's own restrict/approve/kick updates as manual admin actions.
	if s.botID != 0 && update.From.ID == s.botID {
		return
	}

	pending, found, err := s.store.Pending.GetActiveOrEvaluating(ctx, update.Chat.ID, user.ID)
	if err != nil {
		return
	}
	if !found {
		s.reconcileInFlightPostJoinFromChatMember(ctx, update)
		return
	}

	unlock := s.lockPending(pending.ID)
	defer unlock()

	pending, found, err = s.store.Pending.GetActiveOrEvaluating(ctx, update.Chat.ID, user.ID)
	if err != nil || !found {
		return
	}

	var targetStatus, verdict, action string
	deleteServiceMsg := false
	switch pending.Mode {
	case domain.ModeJoinRequest:
		if isActiveChatMember(update.NewChatMember) {
			targetStatus = store.PendingStatusApproved
			verdict = string(domain.VerdictApprove)
			action = "admin_manual_approve"
		} else if update.NewChatMember.MemberStatus() == telego.MemberStatusBanned {
			targetStatus = store.PendingStatusRejected
			verdict = string(domain.VerdictReject)
			action = "admin_manual_reject"
		}
	case domain.ModePostJoin:
		if isNewMemberJoin(update) {
			return
		}
		if isUnrestrictedChatMember(update.NewChatMember) {
			targetStatus = store.PendingStatusApproved
			verdict = string(domain.VerdictApprove)
			action = "admin_manual_unrestrict"
		} else if update.NewChatMember.MemberStatus() == telego.MemberStatusBanned {
			targetStatus = store.PendingStatusRejected
			verdict = string(domain.VerdictReject)
			action = "admin_manual_ban"
			deleteServiceMsg = true
			s.joinMsgTracker.RecordRejection(update.Chat.ID, user.ID)
		} else if update.NewChatMember.MemberStatus() == telego.MemberStatusLeft {
			targetStatus = store.PendingStatusClosed
			verdict = "closed"
			action = "member_left_pending"
			deleteServiceMsg = true
			s.joinMsgTracker.RecordRejection(update.Chat.ID, user.ID)
		}
	}

	if targetStatus == "" {
		return
	}

	groupCfg, err := s.getGroupConfig(ctx, update.Chat.ID)
	if err != nil {
		s.logger.WarnContext(ctx, "load group config during chat_member reconcile failed", "chat_id", update.Chat.ID, "err", err)
	}
	if targetStatus == store.PendingStatusApproved {
		s.rateLimiter.Reset(update.Chat.ID, user.ID)
	}
	eventType := store.AuditEventAdminManual
	var actor *telego.User
	if action == "member_left_pending" {
		eventType = store.AuditEventPendingResolved
	} else {
		actor = &update.From
	}
	s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, pending.Status, targetStatus, verdict, action, pending.ExternalRef, deleteServiceMsg, eventType, actor, user.Username, userDisplayName(user), false)
}

func (s *Service) reconcileInFlightPostJoinFromChatMember(ctx context.Context, update telego.ChatMemberUpdated) {
	if update.NewChatMember == nil || isNewMemberJoin(update) {
		return
	}
	user := update.NewChatMember.MemberUser()
	if !s.joinMsgTracker.HasActiveInFlight(update.Chat.ID, user.ID) {
		return
	}
	if isUnrestrictedChatMember(update.NewChatMember) {
		promptMsgID, _, _, ok := s.joinMsgTracker.ResolveInFlight(update.Chat.ID, user.ID)
		if !ok {
			return
		}
		s.rateLimiter.Reset(update.Chat.ID, user.ID)
		s.joinMsgTracker.ClearOnApproval(update.Chat.ID, user.ID)
		s.deleteGroupMessage(ctx, update.Chat.ID, promptMsgID, "verifying_prompt")
		return
	}
	status := update.NewChatMember.MemberStatus()
	if status != telego.MemberStatusBanned && status != telego.MemberStatusLeft {
		return
	}
	promptMsgID, serviceMsgID, joinDate, ok := s.joinMsgTracker.ResolveInFlight(update.Chat.ID, user.ID)
	if !ok {
		return
	}
	s.joinMsgTracker.RecordRejection(update.Chat.ID, user.ID)
	s.cleanupPostJoinRejectionMessagesAt(ctx, update.Chat.ID, user.ID, promptMsgID, serviceMsgID, joinDate)
}

func (s *Service) processPostJoinMember(ctx context.Context, update telego.ChatMemberUpdated) error {
	if update.Chat.Type == telego.ChatTypeChannel {
		return nil
	}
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
		s.joinMsgTracker.ClearOnApproval(chatID, user.ID)
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType:     store.AuditEventAdminManual,
			ChatID:        chatID,
			UserID:        user.ID,
			Username:      user.Username,
			ActorID:       update.From.ID,
			ActorUsername: update.From.Username,
			Mode:          domain.ModePostJoin,
			Verdict:       string(domain.VerdictApprove),
			Action:        "admin_invite_bypass",
			CreatedAt:     time.Now().UTC(),
		}, auditEventMeta{
			ChatTitle:        update.Chat.Title,
			UserDisplayName:  userDisplayName(user),
			ActorDisplayName: userDisplayName(update.From),
		})
		s.logger.InfoContext(ctx, "skipping post_join check: member added by admin",
			"chat_id", chatID,
			"user_id", user.ID,
			"admin_id", update.From.ID,
		)
		return nil
	}

	rlEnabled := s.isRateLimitEnabled(groupCfg)
	release, acquired := s.joinGate.TryAcquire(chatUserKey{chatID: chatID, userID: user.ID})
	if !acquired {
		if rlEnabled && !s.isOwner(user.ID) {
			decision := s.rateLimiter.CheckAndRecordAttempt(chatID, user.ID)
			if decision.Action == rateLimitTempBanNow {
				s.tempBanRateLimitedUser(ctx, groupCfg, chatID, user.ID, user.Username, userDisplayName(user), update.Chat.Type, "", domain.ModePostJoin, s.joinMsgTracker.ConsumeJoin(chatID, user.ID), decision)
			}
		}
		s.logger.DebugContext(ctx, "dropping duplicate in-flight post_join update", "chat_id", chatID, "user_id", user.ID)
		return nil
	}
	defer release()

	if rlEnabled && !s.isOwner(user.ID) {
		decision := s.rateLimiter.CheckAndRecordAttempt(chatID, user.ID)
		switch decision.Action {
		case rateLimitTempBanNow:
			serviceMsgID := s.waitPostJoinServiceMessage(ctx, chatID, user.ID)
			s.tempBanRateLimitedUser(ctx, groupCfg, chatID, user.ID, user.Username, userDisplayName(user), update.Chat.Type, "", domain.ModePostJoin, serviceMsgID, decision)
			return nil
		case rateLimitAlreadyBanned, rateLimitCooldown:
			s.joinMsgTracker.RecordRejection(chatID, user.ID)
			if _, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, domain.FailActionKick); err != nil {
				s.logger.WarnContext(ctx, "fast kick on rate-limited post_join failed", "chat_id", chatID, "user_id", user.ID, "err", err)
			}
			s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, 0, 0, update.Date)
			s.logger.InfoContext(ctx, "post_join rate limited",
				"chat_id", chatID,
				"user_id", user.ID,
				"reason", decision.Reason,
				"attempts", decision.Attempts,
				"until", decision.Until.Format(time.RFC3339),
			)
			return nil
		}
	}

	// Deduplicate duplicate join updates while an unexpired post_join challenge is already active.
	if s.store != nil && s.store.Pending != nil {
		if existing, found, pErr := s.store.Pending.GetActive(ctx, chatID, user.ID); pErr == nil && found &&
			existing.Mode == domain.ModePostJoin && (existing.ExpiresAt.IsZero() || time.Now().UTC().Before(existing.ExpiresAt)) {
			if err := s.restrictMemberAll(ctx, chatID, user.ID); err != nil {
				s.logger.WarnContext(ctx, "re-restrict member with active post_join pending failed", "chat_id", chatID, "user_id", user.ID, "err", err)
			}
			s.logger.DebugContext(ctx, "post_join deduplicated: active pending exists", "chat_id", chatID, "user_id", user.ID, "pending_id", existing.ID)
			return nil
		}
	}

	s.logger.InfoContext(ctx, "new member joined in post_join mode",
		"chat_id", chatID,
		"chat_title", update.Chat.Title,
		"user_id", user.ID,
		"username", user.Username,
		"display_name", user.FirstName,
		"from_id", update.From.ID,
	)

	// Fast-path for user_group cache hits BEFORE restricting, messaging, or collecting profile/avatar APIs.
	baseProfile := baseUserProfile(chatID, update.Chat.Title, user, nil, "post_join")
	if s.shouldUseAI(groupCfg) && s.evaluator != nil {
		if cachedRes, hit := s.evaluator.LookupCached(ctx, groupCfg, baseProfile); hit {
			switch cachedRes.Verdict {
			case domain.VerdictApprove:
				s.joinMsgTracker.ClearOnApproval(chatID, user.ID)
				s.recordAudit(ctx, groupCfg, store.AuditEntry{
					EventType:     store.AuditEventVerification,
					ChatID:        chatID,
					UserID:        user.ID,
					Username:      user.Username,
					Mode:          domain.ModePostJoin,
					Verdict:       string(domain.VerdictApprove),
					Action:        "unrestrict",
					CompositeRisk: cachedRes.CompositeRisk,
					FromCache:     true,
					Provider:      cachedRes.ProviderName,
					Result:        cachedRes,
					CreatedAt:     time.Now().UTC(),
				}, auditEventMeta{
					ChatTitle:       update.Chat.Title,
					UserDisplayName: userDisplayName(user),
				})
				s.logger.InfoContext(ctx, "post_join cache-approved silently",
					"chat_id", chatID,
					"user_id", user.ID,
					"username", user.Username,
					"composite_risk", cachedRes.CompositeRisk,
					"from_cache", true,
				)
				return nil
			case domain.VerdictReject:
				serviceMsgID := s.waitPostJoinServiceMessage(ctx, chatID, user.ID)
				if rlEnabled {
					s.rateLimiter.RecordRejection(chatID, user.ID)
				}
				if groupCfg.FailAction != domain.FailActionMute {
					s.joinMsgTracker.RecordRejection(chatID, user.ID)
				}
				act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
				actionFailed := err != nil
				if err != nil {
					s.logger.WarnContext(ctx, "apply cached post_join fail action failed", "chat_id", chatID, "user_id", user.ID, "action", groupCfg.FailAction, "err", err)
				}
				s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, 0, serviceMsgID, update.Date)
				s.recordAudit(ctx, groupCfg, store.AuditEntry{
					EventType:     store.AuditEventVerification,
					ChatID:        chatID,
					UserID:        user.ID,
					Username:      user.Username,
					Mode:          domain.ModePostJoin,
					Verdict:       string(domain.VerdictReject),
					Action:        act,
					CompositeRisk: cachedRes.CompositeRisk,
					FromCache:     true,
					Provider:      cachedRes.ProviderName,
					Result:        cachedRes,
					CreatedAt:     time.Now().UTC(),
				}, auditEventMeta{
					ChatTitle:       update.Chat.Title,
					UserDisplayName: userDisplayName(user),
					ActionFailed:    actionFailed,
				})
				s.logger.InfoContext(ctx, "post_join processed from cache",
					"chat_id", chatID,
					"user_id", user.ID,
					"username", user.Username,
					"verdict", string(domain.VerdictReject),
					"action", act,
					"composite_risk", cachedRes.CompositeRisk,
					"from_cache", true,
				)
				return nil
			case domain.VerdictBorderline:
				switch groupCfg.BorderlineAction {
				case domain.BorderlineApprove:
					s.joinMsgTracker.ClearOnApproval(chatID, user.ID)
					s.recordAudit(ctx, groupCfg, store.AuditEntry{
						EventType:     store.AuditEventVerification,
						ChatID:        chatID,
						UserID:        user.ID,
						Username:      user.Username,
						Mode:          domain.ModePostJoin,
						Verdict:       string(domain.VerdictBorderline),
						Action:        "unrestrict",
						CompositeRisk: cachedRes.CompositeRisk,
						FromCache:     true,
						Provider:      cachedRes.ProviderName,
						Result:        cachedRes,
						CreatedAt:     time.Now().UTC(),
					}, auditEventMeta{
						ChatTitle:       update.Chat.Title,
						UserDisplayName: userDisplayName(user),
					})
					s.logger.InfoContext(ctx, "post_join cache borderline-approved silently",
						"chat_id", chatID,
						"user_id", user.ID,
						"username", user.Username,
						"composite_risk", cachedRes.CompositeRisk,
						"from_cache", true,
					)
					return nil
				case domain.BorderlineReject:
					serviceMsgID := s.waitPostJoinServiceMessage(ctx, chatID, user.ID)
					if rlEnabled {
						s.rateLimiter.RecordRejection(chatID, user.ID)
					}
					if groupCfg.FailAction != domain.FailActionMute {
						s.joinMsgTracker.RecordRejection(chatID, user.ID)
					}
					act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
					actionFailed := err != nil
					if err != nil {
						s.logger.WarnContext(ctx, "apply cached post_join borderline fail action failed", "chat_id", chatID, "user_id", user.ID, "err", err)
					}
					s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, 0, serviceMsgID, update.Date)
					s.recordAudit(ctx, groupCfg, store.AuditEntry{
						EventType:     store.AuditEventVerification,
						ChatID:        chatID,
						UserID:        user.ID,
						Username:      user.Username,
						Mode:          domain.ModePostJoin,
						Verdict:       string(domain.VerdictBorderline),
						Action:        act,
						CompositeRisk: cachedRes.CompositeRisk,
						FromCache:     true,
						Provider:      cachedRes.ProviderName,
						Result:        cachedRes,
						CreatedAt:     time.Now().UTC(),
					}, auditEventMeta{
						ChatTitle:       update.Chat.Title,
						UserDisplayName: userDisplayName(user),
						ActionFailed:    actionFailed,
					})
					return nil
				default:
					if err := s.restrictMemberAll(ctx, chatID, user.ID); err != nil {
						s.logger.WarnContext(ctx, "pre-restrict new member (cached borderline) failed", "chat_id", chatID, "user_id", user.ID, "err", err)
					}
					serviceMsgID := s.waitPostJoinServiceMessage(ctx, chatID, user.ID)
					s.handlePostJoinBorderline(ctx, groupCfg, user, baseProfile, cachedRes, 0, serviceMsgID, update.Date)
					return nil
				}
			}
		}
	}

	// Restrict immediately to prevent spam bursts during evaluation / captcha completion.
	if err := s.restrictMemberAll(ctx, chatID, user.ID); err != nil {
		s.logger.WarnContext(ctx, "pre-restrict new member failed", "chat_id", chatID, "user_id", user.ID, "err", err)
	} else {
		s.logger.DebugContext(ctx, "new member pre-restricted during evaluation", "chat_id", chatID, "user_id", user.ID)
	}

	inFlightToken := s.joinMsgTracker.BeginInFlight(chatID, user.ID, update.Date)
	defer s.joinMsgTracker.EndInFlight(chatID, user.ID, inFlightToken)

	serviceMsgID := s.waitPostJoinServiceMessage(ctx, chatID, user.ID)
	s.joinMsgTracker.SetInFlightServiceMsg(chatID, user.ID, inFlightToken, serviceMsgID)

	// When AI evaluation is disabled (globally or via per-group ForceCaptcha), route directly to Web Captcha.
	if !s.shouldUseAI(groupCfg) {
		if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:        makePendingID(chatID, user.ID, domain.ModePostJoin),
			ChatID:           chatID,
			UserID:           user.ID,
			Mode:             domain.ModePostJoin,
			Reason:           FallbackReasonDirectCaptcha,
			GroupConfig:      groupCfg,
			Profile:          baseProfile,
			ServiceMessageID: serviceMsgID,
		}); err != nil {
			s.logger.WarnContext(ctx, "direct web captcha fallback for post_join failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType: store.AuditEventVerification,
			ChatID:    chatID,
			UserID:    user.ID,
			Username:  user.Username,
			Mode:      domain.ModePostJoin,
			Verdict:   string(FallbackReasonDirectCaptcha),
			Action:    "web_captcha",
			CreatedAt: time.Now().UTC(),
		}, auditEventMeta{
			ChatTitle:       update.Chat.Title,
			UserDisplayName: userDisplayName(user),
			SkipPush:        true,
		})
		s.logger.InfoContext(ctx, "post_join routed directly to web captcha",
			"chat_id", chatID,
			"user_id", user.ID,
			"username", user.Username,
			"service_message_id", serviceMsgID,
		)
		return nil
	}

	// Enforce uncached AI evaluation cap before collecting full profile/avatar.
	if rlEnabled && !s.isOwner(user.ID) && !s.rateLimiter.AllowAIEvaluation(chatID, user.ID) {
		s.logger.WarnContext(ctx, "ai evaluation rate limit exceeded for post_join",
			"chat_id", chatID,
			"user_id", user.ID,
			"web_captcha_enabled", s.isWebCaptchaEnabled(),
		)
		if s.isWebCaptchaEnabled() {
			if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
				PendingID:        makePendingID(chatID, user.ID, domain.ModePostJoin),
				ChatID:           chatID,
				UserID:           user.ID,
				Mode:             domain.ModePostJoin,
				Reason:           FallbackReasonDirectCaptcha,
				GroupConfig:      groupCfg,
				Profile:          baseProfile,
				ServiceMessageID: serviceMsgID,
			}); err != nil {
				s.logger.WarnContext(ctx, "ai-cap web captcha fallback for post_join failed", "chat_id", chatID, "user_id", user.ID, "err", err)
			}
			s.recordAudit(ctx, groupCfg, store.AuditEntry{
				EventType: store.AuditEventRateLimit,
				ChatID:    chatID,
				UserID:    user.ID,
				Username:  user.Username,
				Mode:      domain.ModePostJoin,
				Verdict:   "rate_limited",
				Action:    "ai_cap_web_captcha",
				CreatedAt: time.Now().UTC(),
			}, auditEventMeta{
				ChatTitle:       update.Chat.Title,
				UserDisplayName: userDisplayName(user),
			})
			return nil
		}
		s.rateLimiter.RecordRejection(chatID, user.ID)
		s.joinMsgTracker.RecordRejection(chatID, user.ID)
		_, kickErr := s.applyPostJoinFailAction(ctx, chatID, user.ID, domain.FailActionKick)
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, 0, serviceMsgID, update.Date)
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType: store.AuditEventRateLimit,
			ChatID:    chatID,
			UserID:    user.ID,
			Username:  user.Username,
			Mode:      domain.ModePostJoin,
			Verdict:   "rate_limited",
			Action:    "ai_cap_kick",
			CreatedAt: time.Now().UTC(),
		}, auditEventMeta{
			ChatTitle:       update.Chat.Title,
			UserDisplayName: userDisplayName(user),
			ActionFailed:    kickErr != nil,
		})
		return nil
	}

	// Notify the newly muted member immediately by replying to the join service message and mentioning them.
	promptMsgID := s.sendPostJoinVerifyingMessage(ctx, groupCfg, user, serviceMsgID)
	if s.joinMsgTracker.SetInFlightPrompt(chatID, user.ID, inFlightToken, promptMsgID) {
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
		s.logger.InfoContext(ctx, "skipping post_join AI evaluation: already resolved externally",
			"chat_id", chatID,
			"user_id", user.ID,
		)
		return nil
	}

	profile := s.collectUserProfile(ctx, chatID, user, nil, "post_join", groupCfg.EnableAvatarImage)
	evalRes, evalErr := s.evaluator.Evaluate(ctx, groupCfg, profile, false)
	if s.joinMsgTracker.ConsumeManualResolution(chatID, user.ID) {
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
		s.logger.InfoContext(ctx, "skipping post_join AI verdict: already manually resolved by admin",
			"chat_id", chatID,
			"user_id", user.ID,
		)
		return nil
	}
	if serviceMsgID == 0 {
		serviceMsgID = s.joinMsgTracker.ConsumeJoin(chatID, user.ID)
	}
	if evalErr != nil {
		return s.handlePostJoinError(ctx, groupCfg, user, profile, evalErr, promptMsgID, serviceMsgID, update.Date)
	}

	switch evalRes.Verdict {
	case domain.VerdictApprove:
		actionFailed := false
		if err := s.restoreMemberPermissions(ctx, chatID, user.ID); err != nil {
			actionFailed = true
			s.logger.WarnContext(ctx, "restore member permissions failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		s.joinMsgTracker.ClearOnApproval(chatID, user.ID)
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType:     store.AuditEventVerification,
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
		}, auditEventMeta{
			ChatTitle:       profile.ChatTitle,
			UserDisplayName: userDisplayName(user),
			ActionFailed:    actionFailed,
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
		if rlEnabled {
			s.rateLimiter.RecordRejection(chatID, user.ID)
		}
		if groupCfg.FailAction != domain.FailActionMute {
			s.joinMsgTracker.RecordRejection(chatID, user.ID)
		}
		act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
		actionFailed := err != nil
		if err != nil {
			s.logger.WarnContext(ctx, "apply post_join fail action failed", "chat_id", chatID, "user_id", user.ID, "action", groupCfg.FailAction, "err", err)
		}
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, promptMsgID, serviceMsgID, update.Date)
		s.recordAudit(ctx, groupCfg, store.AuditEntry{
			EventType:     store.AuditEventVerification,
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
		}, auditEventMeta{
			ChatTitle:       profile.ChatTitle,
			UserDisplayName: userDisplayName(user),
			ActionFailed:    actionFailed,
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
		s.handlePostJoinBorderline(ctx, groupCfg, user, profile, evalRes, promptMsgID, serviceMsgID, update.Date)
	}
	return nil
}

func (s *Service) handlePostJoinBorderline(ctx context.Context, groupCfg domain.GroupConfig, user telego.User, profile domain.UserProfile, evalRes *domain.EvaluationResult, promptMsgID, serviceMsgID int, joinDate int64) {
	chatID := groupCfg.ChatID
	action := "keep_pending_muted"
	actionFailed := false

	switch groupCfg.BorderlineAction {
	case domain.BorderlineApprove:
		if err := s.restoreMemberPermissions(ctx, chatID, user.ID); err != nil {
			actionFailed = true
			s.logger.Warn("unrestrict (borderline) failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		s.joinMsgTracker.ClearOnApproval(chatID, user.ID)
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
		action = "unrestrict"
	case domain.BorderlineReject:
		if s.isRateLimitEnabled(groupCfg) {
			s.rateLimiter.RecordRejection(chatID, user.ID)
		}
		if groupCfg.FailAction != domain.FailActionMute {
			s.joinMsgTracker.RecordRejection(chatID, user.ID)
		}
		act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
		if err != nil {
			actionFailed = true
			s.logger.Warn("fail action (borderline) failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, promptMsgID, serviceMsgID, joinDate)
		action = act
	default:
		// Keep muted/restricted and invoke pluggable FallbackHandler hook (e.g. Mini App CAPTCHA).
		if err := s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:        makePendingID(chatID, user.ID, domain.ModePostJoin),
			ChatID:           chatID,
			UserID:           user.ID,
			Mode:             domain.ModePostJoin,
			Reason:           FallbackReasonBorderline,
			GroupConfig:      groupCfg,
			Profile:          profile,
			Evaluation:       evalRes,
			PromptMessageID:  promptMsgID,
			ServiceMessageID: serviceMsgID,
		}); err != nil {
			s.logger.Warn("record pending post_join failed", "chat_id", chatID, "user_id", user.ID, "err", err)
		}
	}

	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType:     store.AuditEventVerification,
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
	}, auditEventMeta{
		ChatTitle:       profile.ChatTitle,
		UserDisplayName: userDisplayName(user),
		ActionFailed:    actionFailed,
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

func (s *Service) handlePostJoinError(ctx context.Context, groupCfg domain.GroupConfig, user telego.User, profile domain.UserProfile, evalErr error, promptMsgID, serviceMsgID int, joinDate int64) error {
	chatID := groupCfg.ChatID
	reason := FallbackReasonAPIError
	if errors.Is(evalErr, context.DeadlineExceeded) {
		reason = FallbackReasonTimeout
	}
	s.logger.Warn("AI evaluation failed for post_join", "chat_id", chatID, "user_id", user.ID, "reason", reason, "err", evalErr)

	action := "keep_pending_muted"
	actionFailed := false
	switch groupCfg.ErrorPolicy {
	case domain.ErrorPolicyFailOpen:
		if err := s.restoreMemberPermissions(ctx, chatID, user.ID); err != nil {
			actionFailed = true
		}
		s.joinMsgTracker.ClearOnApproval(chatID, user.ID)
		s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
		action = "fail_open_unrestrict"
	case domain.ErrorPolicyFailClosed:
		if s.isRateLimitEnabled(groupCfg) {
			s.rateLimiter.RecordRejection(chatID, user.ID)
		}
		if groupCfg.FailAction != domain.FailActionMute {
			s.joinMsgTracker.RecordRejection(chatID, user.ID)
		}
		act, err := s.applyPostJoinFailAction(ctx, chatID, user.ID, groupCfg.FailAction)
		if err != nil {
			actionFailed = true
		}
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, user.ID, promptMsgID, serviceMsgID, joinDate)
		action = "fail_closed_" + act
	default:
		_ = s.recordPendingAndInvokeFallback(ctx, FallbackRequest{
			PendingID:        makePendingID(chatID, user.ID, domain.ModePostJoin),
			ChatID:           chatID,
			UserID:           user.ID,
			Mode:             domain.ModePostJoin,
			Reason:           reason,
			GroupConfig:      groupCfg,
			Profile:          profile,
			Err:              evalErr,
			PromptMessageID:  promptMsgID,
			ServiceMessageID: serviceMsgID,
		})
	}

	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType: store.AuditEventVerification,
		ChatID:    chatID,
		UserID:    user.ID,
		Username:  user.Username,
		Mode:      domain.ModePostJoin,
		Verdict:   string(reason),
		Action:    action,
		CreatedAt: time.Now().UTC(),
	}, auditEventMeta{
		ChatTitle:       profile.ChatTitle,
		UserDisplayName: userDisplayName(user),
		ActionFailed:    actionFailed,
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

func (s *Service) waitPostJoinServiceMessage(ctx context.Context, chatID, userID int64) int {
	wait := s.joinServiceMsgWait
	if wait <= 0 {
		wait = defaultJoinServiceMsgWait
	}
	return s.joinMsgTracker.WaitJoin(ctx, chatID, userID, wait)
}

func formatUserMention(userID int64, displayName string) string {
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, userID, html.EscapeString(displayName))
}

func userDisplayName(user telego.User) string {
	return domain.UserProfile{
		FirstName: user.FirstName,
		LastName:  user.LastName,
		Username:  user.Username,
	}.DisplayName()
}

func (s *Service) sendPostJoinVerifyingMessage(ctx context.Context, groupCfg domain.GroupConfig, user telego.User, serviceMsgID int) int {
	if s.bot == nil {
		return 0
	}
	loc := s.resolveLocale(groupCfg, &user)
	mention := formatUserMention(user.ID, userDisplayName(user))
	text := i18n.T(loc, i18n.KeyPostJoinVerifying, mention)

	params := tu.Message(tu.ID(groupCfg.ChatID), text).WithParseMode(telego.ModeHTML)
	if serviceMsgID > 0 {
		params = params.WithReplyParameters(&telego.ReplyParameters{
			MessageID:                serviceMsgID,
			AllowSendingWithoutReply: true,
		})
	}
	msg, err := s.bot.SendMessage(ctx, params)
	if err != nil {
		s.logger.WarnContext(ctx, "send post_join verifying message failed",
			"chat_id", groupCfg.ChatID,
			"user_id", user.ID,
			"service_message_id", serviceMsgID,
			"err", err,
		)
		return 0
	}
	return msg.MessageID
}

func (s *Service) deleteGroupMessage(ctx context.Context, chatID int64, messageID int, kind string) {
	if s.bot == nil || messageID <= 0 {
		return
	}
	if err := s.bot.DeleteMessage(ctx, &telego.DeleteMessageParams{
		ChatID:    tu.ID(chatID),
		MessageID: messageID,
	}); err != nil {
		_, upperDesc, _ := telegramErrInfo(err)
		if strings.Contains(upperDesc, "MESSAGE TO DELETE NOT FOUND") {
			s.logger.DebugContext(ctx, "delete post_join message skipped (already deleted)",
				"chat_id", chatID,
				"message_id", messageID,
				"kind", kind,
			)
			return
		}
		s.logger.WarnContext(ctx, "delete post_join message failed",
			"chat_id", chatID,
			"message_id", messageID,
			"kind", kind,
			"err", err,
		)
	}
}

func (s *Service) cleanupPostJoinRejectionMessages(ctx context.Context, chatID, userID int64, promptMsgID, serviceMsgID int) {
	s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, userID, promptMsgID, serviceMsgID, 0)
}

func (s *Service) cleanupPostJoinRejectionMessagesAt(ctx context.Context, chatID, userID int64, promptMsgID, serviceMsgID int, joinRefUnix int64) {
	s.deleteGroupMessage(ctx, chatID, promptMsgID, "verifying_prompt")
	if serviceMsgID > 0 {
		s.deleteGroupMessage(ctx, chatID, serviceMsgID, "join_service_message")
		if extra := s.joinMsgTracker.ConsumeJoin(chatID, userID); extra > 0 && extra != serviceMsgID {
			s.deleteGroupMessage(ctx, chatID, extra, "join_service_message")
		}
		return
	}
	if joinRefUnix <= 0 {
		joinRefUnix = time.Now().Unix()
	}
	if tracked := s.joinMsgTracker.ConsumeJoinOrExpectLateDelete(chatID, userID, joinRefUnix); tracked > 0 {
		s.deleteGroupMessage(ctx, chatID, tracked, "join_service_message")
	}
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
