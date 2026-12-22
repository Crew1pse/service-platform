package main

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"net/url"
	"strings"
	"time"
)

type tokenMailer interface {
	sendToken(email, purpose, token string) error
}

// Local capture is the default; private mode requires authenticated STARTTLS.
type localMailer struct {
	addr, origin               string
	sender, username, password string
	requireTLS                 bool
}

func (m localMailer) sendToken(email, purpose, token string) error {
	if m.addr == "" {
		return fmt.Errorf("local SMTP disabled")
	}
	host, _, err := net.SplitHostPort(m.addr)
	if err != nil {
		return err
	}
	base, err := url.Parse(m.origin)
	if err != nil || base == nil || base.Host == "" ||
		(base.Scheme != "http" && base.Scheme != "https") || base.User != nil ||
		base.RawQuery != "" || base.Fragment != "" {
		return fmt.Errorf("invalid public base URL")
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/"
	link := base.String() + "#" + purpose + "?token=" + url.QueryEscape(token)

	conn, err := net.DialTimeout("tcp", m.addr, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if m.requireTLS {
		if available, _ := client.Extension("STARTTLS"); !available {
			return fmt.Errorf("SMTP server does not offer STARTTLS")
		}
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
		if err := client.Auth(smtp.PlainAuth("", m.username, m.password, host)); err != nil {
			return err
		}
	}
	sender := m.sender
	if sender == "" {
		sender = "no-reply@platform.demo"
	}
	if err := client.Mail(sender); err != nil {
		return err
	}
	if err := client.Rcpt(email); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	subject := "Verify your Platform account"
	if purpose == "reset" {
		subject = "Reset your Platform password"
	}
	message := "From: " + sender + "\r\nTo: " + email + "\r\nSubject: " + subject +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" +
		"Open the one-time link in your browser:\r\n" + link +
		"\r\nIf you did not request this, ignore this message.\r\n"
	if _, err := writer.Write([]byte(message)); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}
