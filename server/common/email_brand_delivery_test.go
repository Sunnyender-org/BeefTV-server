package common

import (
	"fmt"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise the actual SMTP path without sending mail outside this process.
func TestBeefTVSMTPBrandDoesNotChangeOtherSites(t *testing.T) {
	for _, dedicated := range []bool{false, true} {
		t.Run(fmt.Sprintf("dedicated=%t", dedicated), func(t *testing.T) {
			testSMTPBrandDelivery(t, dedicated)
		})
	}
}

func testSMTPBrandDelivery(t *testing.T, dedicated bool) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	messages := make(chan []byte, 2)
	envelopes := make(chan string, 2)
	serverErrors := make(chan error, 2)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := listener.Accept()
			if err != nil {
				serverErrors <- err
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			wire := textproto.NewConn(conn)
			_ = wire.PrintfLine("220 localhost test SMTP")
			for {
				line, err := wire.ReadLine()
				if err != nil {
					serverErrors <- err
					break
				}
				switch {
				case strings.HasPrefix(line, "EHLO"):
					_ = wire.PrintfLine("250-localhost\r\n250 AUTH PLAIN")
				case strings.HasPrefix(line, "AUTH"):
					_ = wire.PrintfLine("235 authenticated")
				case strings.HasPrefix(line, "MAIL FROM"):
					envelopes <- line
					_ = wire.PrintfLine("250 OK")
				case strings.HasPrefix(line, "RCPT TO"):
					_ = wire.PrintfLine("250 OK")
				case line == "DATA":
					_ = wire.PrintfLine("354 Send message")
					body, err := wire.ReadDotBytes()
					if err != nil {
						serverErrors <- err
						break
					}
					messages <- body
					_ = wire.PrintfLine("250 queued")
				case line == "QUIT":
					_ = wire.PrintfLine("221 Bye")
				default:
					serverErrors <- fmt.Errorf("unexpected SMTP command")
				}
				if line == "QUIT" {
					break
				}
			}
			_ = wire.Close()
		}
	}()

	withSMTPAccountPoolTestState(t, "")
	oldAccount, oldFrom, oldToken, oldName := SMTPAccount, SMTPFrom, SMTPToken, SystemName
	t.Cleanup(func() { SMTPAccount, SMTPFrom, SMTPToken, SystemName = oldAccount, oldFrom, oldToken, oldName })
	SMTPServer = "127.0.0.1"
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	SMTPPort, _ = strconv.Atoi(port)
	SMTPSSLEnabled, SMTPForceAuthLogin = false, false
	SMTPAccount, SMTPFrom, SMTPToken, SystemName = "sender@example.invalid", "sender@example.invalid", "test-password", "BeefAPI"
	// A configured pool must retain the request's display name through selection.
	SMTPAccountPool = `[{"account":"sender@example.invalid","token":"test-password"}]`
	if dedicated {
		BeefTVSMTPAccountPool = `[{"account":"sender@example.invalid","from":"notifications@beeftv.app","token":"test-password"}]`
	}
	if err := SendEmailWithDisplayName("BeefTV", "BeefTV verification", "recipient@example.invalid", "<p>BeefTV</p>"); err != nil {
		t.Fatal(err)
	}
	if err := SendEmail("BeefAPI verification", "recipient@example.invalid", "<p>BeefAPI</p>"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BeefTV", "BeefAPI"} {
		wantAddress := "sender@example.invalid"
		if want == "BeefTV" && dedicated {
			wantAddress = "notifications@beeftv.app"
		}
		select {
		case raw := <-messages:
			message, err := mail.ReadMessage(strings.NewReader(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			from, err := mail.ParseAddress(message.Header.Get("From"))
			if err != nil || from.Name != want || from.Address != wantAddress {
				t.Fatalf("sender brand = %v, err = %v", from, err)
			}
			if envelope := <-envelopes; envelope != "MAIL FROM:<"+wantAddress+">" {
				t.Fatalf("SMTP envelope = %q", envelope)
			}
			if !strings.HasSuffix(message.Header.Get("Message-ID"), "@"+strings.Split(wantAddress, "@")[1]+">") {
				t.Fatal("message ID uses a different sender domain")
			}
		case err := <-serverErrors:
			t.Fatal(err)
		case <-time.After(5 * time.Second):
			t.Fatal("SMTP message was not received")
		}
	}
	if SystemName != "BeefAPI" {
		t.Fatal("BeefTV delivery changed the global brand")
	}
}
