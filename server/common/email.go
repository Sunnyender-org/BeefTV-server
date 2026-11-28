package common

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net/smtp"
	"regexp"
	"slices"
	"strings"
	"time"
)

var emailAddressPattern = regexp.MustCompile(`(?i)[A-Z0-9._%+\-]+@[A-Z0-9.\-]+\.[A-Z]{2,}`)

func maskEmailRecipients(text string) string {
	return emailAddressPattern.ReplaceAllStringFunc(text, MaskEmail)
}

func generateMessageID(from string) (string, error) {
	split := strings.Split(from, "@")
	if len(split) < 2 {
		return "", fmt.Errorf("invalid SMTP account")
	}
	domain := strings.Split(from, "@")[1]
	return fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), GetRandomString(12), domain), nil
}

func shouldUseSMTPLoginAuth(sender SMTPSenderConfig) bool {
	if smtpSenderForceAuthLogin(sender) {
		return true
	}
	return isOutlookServer(sender.Account) || slices.Contains(EmailLoginAuthServerList, sender.Server)
}

func getSMTPAuth(sender SMTPSenderConfig) smtp.Auth {
	if shouldUseSMTPLoginAuth(sender) {
		return LoginAuth(sender.Account, sender.Token)
	}
	return smtp.PlainAuth("", sender.Account, sender.Token, sender.Server)
}

func SendEmail(subject string, receiver string, content string) error {
	if strings.TrimSpace(SMTPAccountPool) != "" {
		return sendEmailWithPool(subject, receiver, content)
	}
	return sendEmailWithConfig(legacySMTPSenderConfig(), subject, receiver, content)
}

// The display name is request-scoped; never mutate the global SystemName.
func SendEmailWithDisplayName(name, subject, receiver, content string) error {
	if name != "BeefTV" {
		return fmt.Errorf("unsupported email display name")
	}
	send := func(sender SMTPSenderConfig, subject, receiver, content string) error {
		return sendEmailWithConfigName(sender, subject, receiver, content, name)
	}
	if strings.TrimSpace(BeefTVSMTPAccountPool) != "" {
		senders, err := normalizeBeefTVSMTPAccountPool(BeefTVSMTPAccountPool)
		if err != nil {
			return err
		}
		return sendEmailWithSenders(senders, subject, receiver, content, send)
	}
	if strings.TrimSpace(SMTPAccountPool) != "" {
		return sendEmailWithPoolUsing(subject, receiver, content, send)
	}
	return send(legacySMTPSenderConfig(), subject, receiver, content)
}

func legacySMTPSenderConfig() SMTPSenderConfig {
	from := strings.TrimSpace(SMTPFrom)
	if from == "" { // for compatibility
		from = strings.TrimSpace(SMTPAccount)
	}
	return SMTPSenderConfig{
		Server:         strings.TrimSpace(SMTPServer),
		Port:           SMTPPort,
		Account:        strings.TrimSpace(SMTPAccount),
		From:           from,
		Token:          SMTPToken,
		SSLEnabled:     &SMTPSSLEnabled,
		ForceAuthLogin: &SMTPForceAuthLogin,
	}
}

type smtpSendFunc func(sender SMTPSenderConfig, subject string, receiver string, content string) error

func sendEmailWithPool(subject string, receiver string, content string) error {
	return sendEmailWithPoolUsing(subject, receiver, content, sendEmailWithConfig)
}

func sendEmailWithPoolUsing(subject string, receiver string, content string, send smtpSendFunc) error {
	senders, err := normalizeSMTPAccountPool(SMTPAccountPool)
	if err != nil {
		return err
	}
	if len(senders) == 0 {
		return send(legacySMTPSenderConfig(), subject, receiver, content)
	}
	return sendEmailWithSenders(senders, subject, receiver, content, send)
}

func sendEmailWithSenders(senders []SMTPSenderConfig, subject, receiver, content string, send smtpSendFunc) error {
	excluded := make(map[string]bool)
	var lastErr error
	for {
		reservation, err := reserveSMTPSenderFrom(senders, excluded)
		if err != nil {
			if lastErr != nil {
				return fmt.Errorf("%w; last SMTP error: %v", err, lastErr)
			}
			return err
		}
		if reservation == nil {
			return fmt.Errorf("发件邮箱不可用")
		}
		excluded[reservation.Key] = true
		err = send(reservation.Config, subject, receiver, content)
		finishSMTPSenderReservation(reservation, err)
		if err == nil {
			return nil
		}
		lastErr = err
	}
}

func splitEmailReceivers(receiver string) []string {
	parts := strings.Split(receiver, ";")
	receivers := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			receivers = append(receivers, part)
		}
	}
	return receivers
}

func sendEmailWithConfig(sender SMTPSenderConfig, subject string, receiver string, content string) error {
	return sendEmailWithConfigName(sender, subject, receiver, content, SystemName)
}

func sendEmailWithConfigName(sender SMTPSenderConfig, subject, receiver, content, displayName string) error {
	sender.From = strings.TrimSpace(sender.From)
	if sender.From == "" {
		sender.From = strings.TrimSpace(sender.Account)
	}
	id, err2 := generateMessageID(sender.From)
	if err2 != nil {
		return err2
	}
	if sender.Server == "" || sender.Account == "" {
		return fmt.Errorf("SMTP 服务器未配置")
	}
	encodedSubject := fmt.Sprintf("=?UTF-8?B?%s?=", base64.StdEncoding.EncodeToString([]byte(subject)))
	mail := []byte(fmt.Sprintf("To: %s\r\n"+
		"From: %s <%s>\r\n"+
		"Subject: %s\r\n"+
		"Date: %s\r\n"+
		"Message-ID: %s\r\n"+ // 添加 Message-ID 头
		"Content-Type: text/html; charset=UTF-8\r\n\r\n%s\r\n",
		receiver, displayName, sender.From, encodedSubject, time.Now().Format(time.RFC1123Z), id, content))
	auth := getSMTPAuth(sender)
	addr := fmt.Sprintf("%s:%d", sender.Server, sender.Port)
	to := splitEmailReceivers(receiver)
	var err error
	if sender.Port == 465 || smtpSenderSSLEnabled(sender) {
		tlsConfig := NewTLSClientConfig(sender.Server)
		conn, err := tls.Dial("tcp", addr, tlsConfig)
		if err != nil {
			return err
		}
		client, err := smtp.NewClient(conn, sender.Server)
		if err != nil {
			_ = conn.Close()
			return err
		}
		defer client.Close()
		if err = client.Auth(auth); err != nil {
			return err
		}
		if err = client.Mail(sender.From); err != nil {
			return err
		}
		for _, receiver := range to {
			if err = client.Rcpt(receiver); err != nil {
				return err
			}
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		_, err = w.Write(mail)
		if err != nil {
			return err
		}
		err = w.Close()
		if err != nil {
			return err
		}
	} else {
		err = smtp.SendMail(addr, auth, sender.From, to, mail)
	}
	if err != nil {
		SysError(fmt.Sprintf("failed to send email to %s: %s", maskEmailRecipients(receiver), maskEmailRecipients(err.Error())))
	}
	return err
}
