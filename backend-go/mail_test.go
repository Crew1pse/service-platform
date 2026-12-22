package main

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestMailerRequiresSTARTTLS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	commands := make(chan []string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			commands <- nil
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = fmt.Fprint(conn, "220 test ESMTP\r\n")
		reader := bufio.NewScanner(conn)
		var seen []string
		for reader.Scan() {
			line := reader.Text()
			seen = append(seen, line)
			if strings.HasPrefix(line, "EHLO") {
				// The server advertises authentication but no STARTTLS.
				_, _ = fmt.Fprint(conn, "250-test\r\n250 AUTH PLAIN\r\n")
			} else {
				_, _ = fmt.Fprint(conn, "500 unexpected command\r\n")
			}
		}
		commands <- seen
	}()

	mailer := localMailer{
		addr: listener.Addr().String(), origin: "https://service.example",
		sender: "accounts@example.com", username: "test-user",
		password: "test-password", requireTLS: true,
	}
	if err := mailer.sendToken("customer@example.com", "verify", "test-token"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("mail without TLS should be rejected: %v", err)
	}
	select {
	case seen := <-commands:
		if len(seen) != 1 || !strings.HasPrefix(seen[0], "EHLO") {
			t.Fatalf("unexpected SMTP commands: %v", seen)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("SMTP test server timed out")
	}
}
