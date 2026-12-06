package mail

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestNoopMailer_NeverLogsBodyOrFullAddress(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)

	err := NoopMailer{}.Send(context.Background(), Message{
		To:       "budi@example.com",
		Subject:  "You're invited",
		HTMLBody: `<a href="https://app.example/invites/SECRET-TOKEN">Accept</a>`,
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	out := buf.String()
	for _, leaked := range []string{"SECRET-TOKEN", "invites/", "budi@"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("log leaked %q: %s", leaked, out)
		}
	}
	if !strings.Contains(out, "example.com") {
		t.Fatalf("log should keep the recipient domain for diagnosis: %s", out)
	}
}

func TestDisabledMailer_RefusesWithErrNotConfigured(t *testing.T) {
	if err := (DisabledMailer{}).Send(context.Background(), Message{To: "budi@example.com"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v, want ErrNotConfigured", err)
	}
}
