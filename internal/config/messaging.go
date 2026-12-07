package config

import (
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// ErrMessagingUnavailable says why first messages are not sent automatically.
var ErrMessagingUnavailable = i18n.E("config.messaging_unavailable")

type MessagingConfig struct {
	Mode          string `json:"mode"`
	Template      string `json:"template"`
	MaxAgeMinutes int    `json:"max_age_minutes"`
}

func DefaultMessaging() MessagingConfig {
	return MessagingConfig{Mode: "off", Template: "Hallo, is {title} nog beschikbaar? Ik heb interesse.", MaxAgeMinutes: 60}
}
func (m MessagingConfig) Validate() error {
	if m.Mode == "automatic" {
		return ErrMessagingUnavailable
	}
	if m.Mode != "" && m.Mode != "off" && m.Mode != "drafts" {
		return i18n.E("config.messaging_mode_invalid")
	}
	if m.Mode == "" || m.Mode == "off" {
		return nil
	}
	if strings.TrimSpace(m.Template) == "" || len([]rune(m.Template)) > 1500 {
		return i18n.E("config.template_length")
	}
	remainder := strings.NewReplacer("{title}", "", "{price}", "", "{city}", "").Replace(m.Template)
	if strings.ContainsAny(remainder, "{}") {
		return i18n.E("config.placeholders")
	}
	if m.MaxAgeMinutes < 1 || m.MaxAgeMinutes > 10080 {
		return i18n.E("config.message_expiry")
	}
	return nil
}
