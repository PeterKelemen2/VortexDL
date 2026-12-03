package mail

import (
	"bytes"
	"fmt"
	htmltemplate "html/template"
	"time"
)

// Templates are html/template, so a username can't inject markup.
var actionHTML = htmltemplate.Must(htmltemplate.New("action").Parse(`<!DOCTYPE html>
<html><body style="margin:0;padding:0;background:#f1f5f9;font-family:Arial,Helvetica,sans-serif;color:#0f172a;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="padding:32px 0;"><tr><td align="center">
<table role="presentation" width="480" cellpadding="0" cellspacing="0" style="background:#ffffff;border-radius:16px;">
<tr><td style="padding:32px 32px 8px 32px;"><h1 style="margin:0;font-size:20px;color:#2563eb;">{{.Heading}}</h1></td></tr>
<tr><td style="padding:8px 32px 0 32px;font-size:14px;line-height:22px;">
<p style="margin:0 0 12px 0;">Hi {{.Username}},</p>
<p style="margin:0 0 24px 0;">{{.Body}}</p></td></tr>
<tr><td style="padding:0 32px 8px 32px;"><a href="{{.Link}}" style="display:inline-block;background:#2563eb;color:#ffffff;text-decoration:none;padding:12px 24px;border-radius:9999px;font-size:14px;font-weight:bold;">{{.Button}}</a></td></tr>
<tr><td style="padding:16px 32px 32px 32px;font-size:12px;color:#64748b;line-height:18px;">
<p style="margin:0 0 8px 0;">If the button doesn't work, copy this link into your browser:</p>
<p style="margin:0;word-break:break-all;">{{.Link}}</p></td></tr>
</table></td></tr></table></body></html>`))

type actionData struct {
	Heading, Username, Body, Button, Link string
}

func action(to, subject string, d actionData) (Message, error) {
	var html bytes.Buffer
	if err := actionHTML.Execute(&html, d); err != nil {
		return Message{}, err
	}
	text := fmt.Sprintf("Hi %s,\n\n%s\n\n%s: %s\n", d.Username, d.Body, d.Button, d.Link)
	return Message{To: to, Subject: subject, Text: text, HTML: html.String()}, nil
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	case d >= time.Hour:
		return "1 hour"
	default:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
}

// VerificationEmail asks the user to confirm their address.
func VerificationEmail(appName, to, username, link string, ttl time.Duration) (Message, error) {
	return action(to, "Confirm your email for "+appName, actionData{
		Heading:  "Confirm your email address",
		Username: username,
		Body:     "Please confirm that this is your email address. The link works for " + humanDuration(ttl) + ".",
		Button:   "Confirm email",
		Link:     link,
	})
}

// PasswordResetEmail carries a password reset link.
func PasswordResetEmail(appName, to, username, link string, ttl time.Duration) (Message, error) {
	return action(to, "Reset your "+appName+" password", actionData{
		Heading:  "Reset your password",
		Username: username,
		Body: "Someone asked to reset the password of your account. The link works for " + humanDuration(ttl) +
			". If it wasn't you, ignore this email: your password stays the same.",
		Button: "Choose a new password",
		Link:   link,
	})
}
