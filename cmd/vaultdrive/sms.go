package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/sms"
)

// smsConfig is the text message provider (internal/sms) and its limits.
type smsConfig struct {
	sender     sms.Sender
	maxPerHour int
	prefixes   []string
}

// smsFromEnv reads the text message settings. Without
// VAULTDRIVE_SMS_PROVIDER the server sends no text messages; a provider's
// setting without it is an error, so that a typo doesn't leave it off.
func smsFromEnv() (smsConfig, error) {
	var cfg smsConfig
	provider := strings.ToLower(envString("VAULTDRIVE_SMS_PROVIDER", ""))
	maxPerHour := envInt("VAULTDRIVE_SMS_MAX_PER_HOUR", 100)
	if maxPerHour <= 0 {
		return cfg, errors.New("VAULTDRIVE_SMS_MAX_PER_HOUR must be at least 1")
	}
	cfg.maxPerHour = int(maxPerHour)
	prefixes, err := sms.ParseCountries(envString("VAULTDRIVE_SMS_ALLOWED_COUNTRIES", ""))
	if err != nil {
		return cfg, fmt.Errorf("VAULTDRIVE_SMS_ALLOWED_COUNTRIES: %w", err)
	}
	cfg.prefixes = prefixes
	twilio := &sms.Twilio{
		AccountSID:          envString("VAULTDRIVE_SMS_TWILIO_ACCOUNT_SID", ""),
		AuthToken:           envString("VAULTDRIVE_SMS_TWILIO_AUTH_TOKEN", ""),
		From:                envString("VAULTDRIVE_SMS_TWILIO_FROM", ""),
		MessagingServiceSID: envString("VAULTDRIVE_SMS_TWILIO_MESSAGING_SERVICE_SID", ""),
	}
	webhook := &sms.Webhook{
		URL:    envString("VAULTDRIVE_SMS_WEBHOOK_URL", ""),
		Secret: envString("VAULTDRIVE_SMS_WEBHOOK_SECRET", ""),
	}
	switch provider {
	case "":
		if *twilio != (sms.Twilio{}) || webhook.URL != "" || webhook.Secret != "" {
			return cfg, errors.New("SMS provider settings are set without VAULTDRIVE_SMS_PROVIDER: set it to twilio or webhook")
		}
		return cfg, nil
	case "twilio":
		if err := twilio.Check(); err != nil {
			return cfg, fmt.Errorf("VAULTDRIVE_SMS_TWILIO_*: %w", err)
		}
		cfg.sender = twilio
	case "webhook":
		if webhook.URL == "" {
			return cfg, errors.New("VAULTDRIVE_SMS_WEBHOOK_URL is required with VAULTDRIVE_SMS_PROVIDER=webhook")
		}
		if err := webhook.Check(); err != nil {
			return cfg, fmt.Errorf("VAULTDRIVE_SMS_WEBHOOK_URL: %w", err)
		}
		cfg.sender = webhook
	default:
		return cfg, fmt.Errorf("VAULTDRIVE_SMS_PROVIDER is %q: use twilio or webhook", provider)
	}
	return cfg, nil
}
