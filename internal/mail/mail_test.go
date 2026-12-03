package mail

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
)

func TestBuildIsParsable(t *testing.T) {
	msg, err := VerificationEmail("VortexDL", "bob@example.com", `<script>alert(1)</script>`, "http://nas.local:8080/verify-email?token=abc", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Build(mail.Address{Name: "VortexDL", Address: "noreply@nas.local"}, msg, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("To") != "<bob@example.com>" || !strings.Contains(m.Header.Get("Subject"), "VortexDL") {
		t.Fatalf("headers: %v", m.Header)
	}
	mt, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if mt != "multipart/alternative" {
		t.Fatalf("content type %q", mt)
	}
	mr := multipart.NewReader(m.Body, params["boundary"])
	var bodies []string
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p) // multipart decodes quoted-printable
		bodies = append(bodies, string(b))
	}
	if len(bodies) != 2 || !strings.Contains(bodies[0], "http://nas.local:8080/verify-email?token=abc") {
		t.Fatalf("bodies: %q", bodies)
	}
	if strings.Contains(bodies[1], "<script>") || !strings.Contains(bodies[1], "&lt;script&gt;") {
		t.Fatal("username not escaped in the HTML part")
	}
	if !strings.Contains(bodies[0], "24 hours") {
		t.Fatalf("TTL not in the text: %q", bodies[0])
	}
}

func TestBuildRejectsHeaderInjection(t *testing.T) {
	from := mail.Address{Address: "a@b.c"}
	if _, err := Build(from, Message{To: "x@y.z\r\nBcc: evil@z.z", Subject: "s"}, time.Now()); err == nil {
		t.Fatal("recipient with a line break accepted")
	}
	if _, err := Build(from, Message{To: "x@y.z", Subject: "s\r\nBcc: evil@z.z"}, time.Now()); err == nil {
		t.Fatal("subject with a line break accepted")
	}
}

// fakeSMTP is a minimal plain-text SMTP server that records one message.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	from string
	to   []string
	data string
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
		say("220 fake ESMTP")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "MAIL FROM:"):
				f.mu.Lock()
				f.from = strings.TrimSpace(line[10:])
				f.mu.Unlock()
				say("250 ok")
			case strings.HasPrefix(cmd, "RCPT TO:"):
				f.mu.Lock()
				f.to = append(f.to, strings.TrimSpace(line[8:]))
				f.mu.Unlock()
				say("250 ok")
			case cmd == "DATA":
				say("354 go ahead")
				var b strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					b.WriteString(l)
				}
				f.mu.Lock()
				f.data = b.String()
				f.mu.Unlock()
				say("250 queued")
			case cmd == "QUIT":
				say("221 bye")
				return
			default:
				say("502 not implemented")
			}
		}
	}()
	return f
}

func TestSMTPSend(t *testing.T) {
	f := startFakeSMTP(t)
	_, port, _ := net.SplitHostPort(f.ln.Addr().String())
	p, _ := strconv.Atoi(port)
	s := NewSMTPSender(config.SMTP{
		Host: "127.0.0.1", Port: p, Security: config.SMTPNone,
		From: "noreply@nas.local", FromName: "VortexDL", Timeout: 5 * time.Second,
	})
	msg, _ := PasswordResetEmail("VortexDL", "bob@example.com", "bob", "http://nas.local/reset-password?token=t", 30*time.Minute)
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.from != "<noreply@nas.local>" || len(f.to) != 1 || f.to[0] != "<bob@example.com>" {
		t.Fatalf("envelope: from=%q to=%q", f.from, f.to)
	}
	if !strings.Contains(f.data, "Subject: Reset your VortexDL password") || !strings.Contains(f.data, "30 minutes") {
		t.Fatalf("data: %q", f.data)
	}
}

func TestSTARTTLSRequired(t *testing.T) {
	f := startFakeSMTP(t) // offers no STARTTLS
	_, port, _ := net.SplitHostPort(f.ln.Addr().String())
	p, _ := strconv.Atoi(port)
	s := NewSMTPSender(config.SMTP{Host: "127.0.0.1", Port: p, Security: config.SMTPStartTLS, From: "a@b.c", Timeout: 5 * time.Second})
	err := s.Send(context.Background(), Message{To: "x@y.z", Subject: "s", Text: "t", HTML: "h"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v, want a STARTTLS error instead of a plain-text fallback", err)
	}
}

type recordingSender struct {
	mu   sync.Mutex
	msgs []Message
}

func (r *recordingSender) Send(_ context.Context, m Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, m)
	return nil
}

func TestMailerWait(t *testing.T) {
	rec := &recordingSender{}
	m := NewMailer(rec, slog.New(slog.DiscardHandler))
	for range 10 {
		m.SendAsync(Message{To: "a@b.c"})
	}
	if err := m.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rec.msgs) != 10 {
		t.Fatalf("sent %d, want 10", len(rec.msgs))
	}
}
