package notification

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

func sendMail(ctx context.Context, attempt domain.MailAttempt) error {
	switch attempt.Settings.Driver {
	case domain.MailDriverSMTP:
		return deliverSMTP(ctx, attempt)
	case domain.MailDriverSendmail:
		return deliverSendmail(ctx, attempt)
	default:
		return fmt.Errorf("mail driver is disabled or unsupported")
	}
}

func deliverSMTP(ctx context.Context, attempt domain.MailAttempt) error {
	settings := attempt.Settings
	address := net.JoinHostPort(settings.Host, fmt.Sprint(settings.Port))
	dialer := &net.Dialer{Timeout: deliveryTimeout}
	var connection net.Conn
	var err error
	tlsConfig := &tls.Config{ServerName: settings.Host, MinVersion: tls.VersionTLS12}
	if settings.TLSMode == domain.MailTLSImplicit {
		connection, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		connection, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return fmt.Errorf("connect SMTP: %w", err)
	}
	defer connection.Close()
	stopCancellation := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopCancellation()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	} else {
		_ = connection.SetDeadline(time.Now().Add(deliveryTimeout))
	}
	client, err := smtp.NewClient(connection, settings.Host)
	if err != nil {
		return fmt.Errorf("start SMTP: %w", err)
	}
	defer client.Close()
	if settings.TLSMode == domain.MailTLSStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("SMTP server does not support STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("start SMTP TLS: %w", err)
		}
	}
	if settings.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", settings.Username, string(attempt.Password), settings.Host)); err != nil {
			return fmt.Errorf("authenticate SMTP: %w", err)
		}
	}
	if err := client.Mail(settings.FromEmail); err != nil {
		return fmt.Errorf("set SMTP sender: %w", err)
	}
	if err := client.Rcpt(attempt.Recipient); err != nil {
		return fmt.Errorf("set SMTP recipient: %w", err)
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("open SMTP message: %w", err)
	}
	if err := writeMessage(writer, attempt); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finish SMTP message: %w", err)
	}
	// DATA's positive completion reply transfers responsibility to the server.
	// A failed QUIT cannot undo that acceptance or justify resending the message.
	_ = client.Quit()
	return nil
}

func deliverSendmail(ctx context.Context, attempt domain.MailAttempt) error {
	path := ""
	for _, candidate := range []string{"/usr/sbin/sendmail", "/usr/lib/sendmail"} {
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			path = candidate
			break
		}
	}
	if path == "" {
		return fmt.Errorf("sendmail executable is unavailable")
	}
	var message bytes.Buffer
	if err := writeMessage(&message, attempt); err != nil {
		return err
	}
	command := exec.CommandContext(ctx, path, "-i", "-f", attempt.Settings.FromEmail, "--", attempt.Recipient)
	command.Stdin = &message
	command.Stderr = io.Discard
	command.WaitDelay = time.Second
	if err := command.Run(); err != nil {
		return fmt.Errorf("deliver with sendmail: %w", err)
	}
	return nil
}

func writeMessage(target io.Writer, attempt domain.MailAttempt) error {
	from := (&mail.Address{Name: attempt.Settings.FromName, Address: attempt.Settings.FromEmail}).String()
	to := (&mail.Address{Address: attempt.Recipient}).String()
	subject := mime.QEncoding.Encode("UTF-8", attempt.Subject)
	body := stringsReplaceNewlines(attempt.Body)
	writer := bufio.NewWriter(target)
	messageHost := attempt.Settings.Host
	if messageHost == "" {
		_, messageHost, _ = strings.Cut(attempt.Settings.FromEmail, "@")
	}
	if _, err := fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n",
		from, to, subject, attempt.Event.CreatedAt.Format(time.RFC1123Z), attempt.Event.ID,
		messageHost, body); err != nil {
		return fmt.Errorf("write SMTP message: %w", err)
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("flush SMTP message: %w", err)
	}
	return nil
}

func stringsReplaceNewlines(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.ReplaceAll(value, "\n", "\r\n")
}
