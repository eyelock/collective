package channels

import (
	"context"
	"fmt"
	"net/smtp"

	emailadapter "github.com/eyelock/collective/adapters/email"
)

// EmailAdapter delivers notifications over SMTP using per-instance credentials
// fetched from the designated notification sender integration (ADR-0102 §6).
// Constructed via NewEmailAdapterFromCreds — env vars SMTP_HOST/SMTP_PORT/
// SMTP_FROM are removed (remove-don't-retire).
type EmailAdapter struct {
	cfg      emailadapter.Config
	sendMail func(addr string, a smtp.Auth, from string, to []string, msg []byte) error
}

// NewEmailAdapterFromCreds builds an EmailAdapter from the decrypted credential
// map of the designated notification sender integration row. dial opens its
// connections (see emailadapter.Config.Dial).
func NewEmailAdapterFromCreds(creds map[string]string, dial emailadapter.DialFunc) *EmailAdapter {
	cfg := emailadapter.ConfigFromCreds(creds)
	cfg.Dial = dial
	return &EmailAdapter{cfg: cfg, sendMail: emailadapter.BuildSender(cfg)}
}

func (*EmailAdapter) Type() string { return "email" }

func (e *EmailAdapter) Deliver(_ context.Context, d DeliveryRequest) (string, error) {
	subject := Subject(d.Type)
	body := fmt.Sprintf(
		"Hi %s,\n\n%s\n\nView in Collective: %s\n\n— Collective (%s)\n",
		d.RecipientName, d.Preview, d.DeepLink, d.CollectiveSlug,
	)
	// A message about no subject, such as a code, names none.
	var subjectHeader string
	if d.SubjectID != "" {
		body += "\n--\nX-Collective-Subject-ID: " + d.SubjectID + "\n"
		subjectHeader = "X-Collective-Subject-ID: " + d.SubjectID + "\r\n"
	}
	from := e.cfg.FromAddress
	if e.cfg.FromName != "" {
		from = fmt.Sprintf("%q <%s>", e.cfg.FromName, e.cfg.FromAddress)
	}
	var replyHeaders string
	if d.ReplyTo != "" {
		replyHeaders = "Reply-To: " + d.ReplyTo + "\r\n"
		if mark := emailadapter.ThreadMark(d.SubjectID); mark != "" {
			subject += " " + mark
		}
	}
	if d.ReplyToken != "" {
		replyHeaders += "X-Collective-Reply-Token: " + d.ReplyToken + "\r\n"
	}
	msg := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nAuto-Submitted: auto-generated\r\nPrecedence: bulk\r\n%sX-Collective-Notification-Type: %s\r\n%s\r\n%s",
		from, d.Address, subject, subjectHeader, d.Type, replyHeaders, body,
	)
	addr := e.cfg.SMTPHost + ":" + e.cfg.SMTPPort
	var auth smtp.Auth
	if e.cfg.Username != "" {
		auth = smtp.PlainAuth("", e.cfg.Username, e.cfg.Password, e.cfg.SMTPHost)
	}
	if err := e.sendMail(addr, auth, e.cfg.FromAddress, []string{d.Address}, []byte(msg)); err != nil {
		return StatusRetry, err
	}
	return StatusOK, nil
}
