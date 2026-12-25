package secrets_test

import (
	"slices"
	"strings"
	"testing"

	"getspin/internal/secrets"
)

func TestInVariable(t *testing.T) {
	for name, value := range map[string]string{
		"VITE_STRIPE_SECRET": "", "VITE_URL": "https://user:pass@host", "VITE_A": "AKIAABCDEFGHIJKLMNOP", "VITE_B": "sk_live_x",
	} {
		if !secrets.InVariable(name, value) {
			t.Errorf("%s was not flagged", name)
		}
	}
	if secrets.InVariable("VITE_API_URL", "https://api.example.com") {
		t.Error("a plain URL was flagged")
	}
}

func find(text string, known map[string]string) []string {
	s := secrets.NewScanner(known)
	_, _ = s.Write([]byte(text))
	return s.Found()
}

// The samples are joined here so that no complete one is in this file.
func TestScannerFindsSecrets(t *testing.T) {
	body := strings.Repeat("aB3dE5", 12)
	for kind, text := range map[string]string{
		"a private key":         "-----BEGIN RSA PRIVATE KEY-----\n" + body,
		"an AWS access key":     `k="AKIA` + `QWERTYUIOPASDFGH"`,
		"a GitHub token":        "ghp_" + body[:36],
		"an npm token":          "npm_" + body[:36] + ";",
		"a Stripe secret key":   "sk_live_" + body[:24],
		"an AI provider key":    "sk-ant-" + body[:30],
		"a Slack token":         "xoxb-" + "123456789012-" + body[:20],
		"the value of MY_TOKEN": "x hunter2222 x",
	} {
		if got := find(text, map[string]string{"MY_TOKEN": "hunter2222", "EMPTY": ""}); !slices.Equal(got, []string{kind}) {
			t.Errorf("%s: got %v", kind, got)
		}
	}
	// An escaped line break, as in a JavaScript string.
	if got := find(`"-----BEGIN PRIVATE KEY-----\n`+body+`"`, nil); len(got) != 1 {
		t.Errorf("a key inside a string was missed: %v", got)
	}
}

func TestScannerAcceptsOrdinaryCode(t *testing.T) {
	for _, text := range []string{
		"", `if(k.includes("-----BEGIN PRIVATE KEY-----"))throw Error("-----END PRIVATE KEY-----")`,
		"AKIAIOSFODNN7" + "EXAMPLE", "pk_live_" + strings.Repeat("a", 24), "new URL('https://user:pass@example.com')", "sk-loading sk_live_", "task-ant-design-something-long-enough",
	} {
		if got := find(text, nil); len(got) > 0 {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

func TestScannerFindsSecretsBetweenWrites(t *testing.T) {
	secret := "AKIA" + "QWERTYUIOPASDFGH"
	for _, before := range []int{0, 10, 1<<20 - 10, 1<<20 + 10, 3<<20 - 5} {
		s := secrets.NewScanner(nil)
		text := strings.Repeat(" ", before) + secret + strings.Repeat(" ", 2<<20)
		for len(text) > 0 {
			n := min(len(text), 32<<10+7)
			_, _ = s.Write([]byte(text[:n]))
			text = text[n:]
		}
		if got := s.Found(); len(got) != 1 {
			t.Errorf("at %d: got %v", before, got)
		}
	}
}

func BenchmarkScanner(b *testing.B) {
	chunk := []byte(strings.Repeat(`function a(e,t){return e.b?t.c("some text",1):null}`, 1000))
	b.SetBytes(int64(len(chunk)))
	s := secrets.NewScanner(map[string]string{"T": "hunter2222"})
	for b.Loop() {
		_, _ = s.Write(chunk)
	}
}
