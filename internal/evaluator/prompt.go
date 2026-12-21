package evaluator

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/provider"
)

const (
	qSpamScore          = "spam_score"
	qCrawlingBotScore   = "crawling_bot_score"
	qLanguageMatchScore = "language_match_score"
	qDetectedLanguage   = "detected_language"
	qAuthenticityScore  = "profile_authenticity_score"
	qAvatarRisk           = "avatar_risk"
	qCustomRulesViolation = "custom_rules_violation_score"
	qOverallRisk          = "overall_risk"
)

type untrustedProfilePayload struct {
	UserID                     int64                     `json:"user_id"`
	AccountIDDigits            int                       `json:"account_id_digits"`
	IsBot                      bool                      `json:"is_bot"`
	FirstName                  string                    `json:"first_name"`
	LastName                   string                    `json:"last_name,omitempty"`
	Username                   string                    `json:"username,omitempty"`
	HasUsername                bool                      `json:"has_username"`
	LanguageCode               string                    `json:"language_code,omitempty"`
	IsPremium                  bool                      `json:"is_premium"`
	AddedToAttachmentMenu      bool                      `json:"added_to_attachment_menu"`
	Bio                        string                    `json:"bio,omitempty"`
	HasBio                     bool                      `json:"has_bio"`
	ActiveUsernames            []string                  `json:"active_usernames,omitempty"`
	Birthdate                  string                    `json:"birthdate,omitempty"`
	PersonalChat               *domain.LinkedChatInfo    `json:"personal_chat,omitempty"`
	HasPersonalChat            bool                      `json:"has_personal_chat"`
	BusinessIntro              *domain.BusinessIntroInfo `json:"business_intro,omitempty"`
	HasBusinessIntro           bool                      `json:"has_business_intro"`
	HasEmojiStatus             bool                      `json:"has_emoji_status"`
	AccentColorID              *int                      `json:"accent_color_id,omitempty"`
	ProfileAccentColorID       *int                      `json:"profile_accent_color_id,omitempty"`
	HasPrivateForwards         bool                      `json:"has_private_forwards"`
	HasRestrictedVoiceAndVideo bool                      `json:"has_restricted_voice_and_video"`
	InviteLink                 *domain.InviteLinkInfo    `json:"invite_link,omitempty"`
	ProfilePhotoCount          int                       `json:"profile_photo_count"`
	HasAvatarImage             bool                      `json:"has_avatar_image"`
	AvatarMIMEType             string                    `json:"avatar_mime_type,omitempty"`
	ProfileAudioCount          int                       `json:"profile_audio_count"`
	FirstProfileAudioTitle     string                    `json:"first_profile_audio_title,omitempty"`
	ProfileGiftCount           int                       `json:"profile_gift_count"`
	JoinSource                 string                    `json:"join_source"`
}

type groupContextPayload struct {
	ChatTitle        string   `json:"chat_title,omitempty"`
	ChatDescription  string   `json:"chat_description,omitempty"`
	AllowedLanguages []string `json:"allowed_languages,omitempty"`
	CustomRules      string   `json:"custom_rules,omitempty"`
}

// BuildDecisionRequest constructs a prompt-injection-safe multimodal DecisionRequest
// using the embedded default prompt configuration.
func BuildDecisionRequest(groupCfg domain.GroupConfig, profile domain.UserProfile, model string) *provider.DecisionRequest {
	return BuildDecisionRequestWithPrompts(DefaultPromptConfig(), groupCfg, profile, model)
}

// BuildDecisionRequestWithPrompts constructs a prompt-injection-safe multimodal DecisionRequest
// using the provided structured PromptConfig (falling back to DefaultPromptConfig when nil).
func BuildDecisionRequestWithPrompts(promptCfg *PromptConfig, groupCfg domain.GroupConfig, profile domain.UserProfile, model string) *provider.DecisionRequest {
	if promptCfg == nil {
		promptCfg = DefaultPromptConfig()
	}

	gCtx := groupContextPayload{
		ChatTitle:        strings.TrimSpace(profile.ChatTitle),
		ChatDescription:  firstNonEmpty(strings.TrimSpace(groupCfg.GroupDescription), strings.TrimSpace(profile.ChatDescription)),
		AllowedLanguages: domain.NormalizeLanguages(groupCfg.AllowedLanguages),
		CustomRules:      strings.TrimSpace(groupCfg.CustomRules),
	}
	gCtxJSON, _ := json.MarshalIndent(gCtx, "", "  ")

	hasAvatar := profile.Avatar != nil && len(profile.Avatar.Bytes) > 0 && groupCfg.EnableAvatarImage
	avatarMIME := ""
	if hasAvatar {
		avatarMIME = profile.Avatar.MIMEType
	}

	profileAudioCount := profile.ProfileAudioCount
	if profileAudioCount == 0 && strings.TrimSpace(profile.FirstProfileAudioTitle) != "" {
		profileAudioCount = 1
	}

	uPayload := untrustedProfilePayload{
		UserID:                     profile.UserID,
		AccountIDDigits:            len(strconv.FormatInt(profile.UserID, 10)),
		IsBot:                      profile.IsBot,
		FirstName:                  profile.FirstName,
		LastName:                   profile.LastName,
		Username:                   profile.Username,
		HasUsername:                strings.TrimSpace(profile.Username) != "",
		LanguageCode:               profile.LanguageCode,
		IsPremium:                  profile.IsPremium,
		AddedToAttachmentMenu:      profile.AddedToAttachmentMenu,
		Bio:                        profile.Bio,
		HasBio:                     strings.TrimSpace(profile.Bio) != "",
		ActiveUsernames:            profile.ActiveUsernames,
		Birthdate:                  profile.Birthdate,
		PersonalChat:               profile.PersonalChat,
		HasPersonalChat:            profile.PersonalChat != nil,
		BusinessIntro:              profile.BusinessIntro,
		HasBusinessIntro:           profile.BusinessIntro != nil,
		HasEmojiStatus:             profile.HasEmojiStatus,
		AccentColorID:              profile.AccentColorID,
		ProfileAccentColorID:       profile.ProfileAccentColorID,
		HasPrivateForwards:         profile.HasPrivateForwards,
		HasRestrictedVoiceAndVideo: profile.HasRestrictedVoiceAndVideo,
		InviteLink:                 profile.InviteLink,
		ProfilePhotoCount:          profile.ProfilePhotoCount,
		HasAvatarImage:             hasAvatar,
		AvatarMIMEType:             avatarMIME,
		ProfileAudioCount:          profileAudioCount,
		FirstProfileAudioTitle:     profile.FirstProfileAudioTitle,
		ProfileGiftCount:           profile.ProfileGiftCount,
		JoinSource:                 profile.JoinSource,
	}
	uJSON, _ := json.MarshalIndent(uPayload, "", "  ")

	groupTag := promptCfg.InputTemplate.GroupContextTag
	profileTag := promptCfg.InputTemplate.UserProfileTag

	var sb strings.Builder
	sb.WriteString(string(promptCfg.InputTemplate.SystemPreamble))
	sb.WriteString("\n\n<" + groupTag + ">\n")
	sb.Write(gCtxJSON)
	sb.WriteString("\n</" + groupTag + ">")
	if gCtx.CustomRules != "" {
		sb.WriteString("\n\n")
		sb.WriteString(string(promptCfg.InputTemplate.CustomRulesPriorityNote))
	}
	sb.WriteString("\n\n<" + profileTag + ">\n")
	sb.Write(uJSON)
	sb.WriteString("\n</" + profileTag + ">\n")
	if hasAvatar {
		sb.WriteString("\n")
		sb.WriteString(promptCfg.InputTemplate.AvatarAttachedNote)
	}

	input := []provider.InputPart{
		{Kind: provider.KindText, Text: sb.String()},
	}
	if hasAvatar {
		input = append(input, provider.InputPart{
			Kind:     provider.KindImage,
			MIMEType: avatarMIME,
			Data:     profile.Avatar.Bytes,
		})
	}

	questions := make(map[string]provider.QuestionSpec, 8)

	if groupCfg.EnableSpam {
		q := promptCfg.Questions[qSpamScore]
		questions[qSpamScore] = provider.QuestionSpec{
			Type:          q.Type,
			Instructions:  string(q.Instructions),
			ScoreCriteria: cloneStringSlice(q.ScoreCriteria),
		}
	}

	if groupCfg.EnableCrawlingBot {
		q := promptCfg.Questions[qCrawlingBotScore]
		questions[qCrawlingBotScore] = provider.QuestionSpec{
			Type:          q.Type,
			Instructions:  string(q.Instructions),
			ScoreCriteria: cloneStringSlice(q.ScoreCriteria),
		}
	}

	if groupCfg.EnableLanguage && len(gCtx.AllowedLanguages) > 0 {
		q := promptCfg.Questions[qLanguageMatchScore]
		questions[qLanguageMatchScore] = provider.QuestionSpec{
			Type:          q.Type,
			Instructions:  strings.ReplaceAll(string(q.Instructions), "{{allowed_languages}}", strings.Join(gCtx.AllowedLanguages, ", ")),
			ScoreCriteria: cloneStringSlice(q.ScoreCriteria),
		}
	}

	detectQ := promptCfg.Questions[qDetectedLanguage]
	langChoices := make(map[string]string, len(promptCfg.LanguageDescriptions.Common)+len(gCtx.AllowedLanguages)+len(detectQ.ChoiceCriteria))
	for code, desc := range promptCfg.LanguageDescriptions.Common {
		langChoices[code] = desc
	}
	for _, code := range gCtx.AllowedLanguages {
		if _, exists := langChoices[code]; !exists {
			langChoices[code] = promptCfg.LanguagePromptDesc(code)
		}
	}
	for code, desc := range detectQ.ChoiceCriteria {
		langChoices[code] = desc
	}

	questions[qDetectedLanguage] = provider.QuestionSpec{
		Type:           detectQ.Type,
		Instructions:   string(detectQ.Instructions),
		ChoiceCriteria: langChoices,
	}

	if groupCfg.EnableAuthenticity {
		q := promptCfg.Questions[qAuthenticityScore]
		questions[qAuthenticityScore] = provider.QuestionSpec{
			Type:          q.Type,
			Instructions:  string(q.Instructions),
			ScoreCriteria: cloneStringSlice(q.ScoreCriteria),
		}
	}

	if hasAvatar {
		q := promptCfg.Questions[qAvatarRisk]
		questions[qAvatarRisk] = provider.QuestionSpec{
			Type:         q.Type,
			Instructions: string(q.Instructions),
		}
	}

	if gCtx.CustomRules != "" {
		q := promptCfg.Questions[qCustomRulesViolation]
		questions[qCustomRulesViolation] = provider.QuestionSpec{
			Type:          q.Type,
			Instructions:  strings.ReplaceAll(string(q.Instructions), "{{custom_rules}}", gCtx.CustomRules),
			ScoreCriteria: cloneStringSlice(q.ScoreCriteria),
		}
	}

	overallQ := promptCfg.Questions[qOverallRisk]
	questions[qOverallRisk] = provider.QuestionSpec{
		Type:           overallQ.Type,
		Instructions:   string(overallQ.Instructions),
		ChoiceCriteria: cloneStringMap(overallQ.ChoiceCriteria),
	}

	return &provider.DecisionRequest{
		Model:     model,
		Input:     input,
		Questions: questions,
	}
}

func cloneStringSlice(src []string) []string {
	if len(src) == 0 {
		return nil
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
