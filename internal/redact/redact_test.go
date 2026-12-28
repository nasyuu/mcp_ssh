package redact

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// One table entry per default rule: every default rule must have at least one
// hit and one miss so a silently broken pattern fails the suite.
func TestText_DefaultRules(t *testing.T) {
	r := New()
	tests := []struct {
		name string
		in   string
		want string
	}{
		// key/value family
		{"password", "password=hunter2", "password=[REDACTED]"},
		{"password upper", "PASSWORD: hunter2", "PASSWORD: [REDACTED]"},
		{"password json", `{"password": "hunter2", "user": "bob"}`, `{"password": "[REDACTED]", "user": "bob"}`},
		{"password snake prefix", "db_password=hunter2;host=db", "db_password=[REDACTED];host=db"},
		{"password quoted", `password="hunter2"`, `password="[REDACTED]"`},
		{"password single quoted", `password='hunter2'`, `password='[REDACTED]'`},
		{"password yaml", "- password: hunter2\n", "- password: [REDACTED]\n"},
		{"password empty", "password=", "password="},
		{"password empty quoted", `password: ""`, `password: ""`},
		{"passwordless not a key", "passwordless=true", "passwordless=true"},
		{"passwd", "passwd: hunter2", "passwd: [REDACTED]"},
		{"pwd env style", "pwd=/home/user", "pwd=[REDACTED]"},
		{"passphrase", "passphrase=hunter2", "passphrase=[REDACTED]"},
		{"token", "token=hunter2", "token=[REDACTED]"},
		{"token_count not a key", "token_count: 5", "token_count: 5"},
		{"secret", "secret: hunter2", "secret: [REDACTED]"},
		{"secret_name not a key", "secret_name: db", "secret_name: db"},
		{"api_key snake", "api_key=hunter2", "api_key=[REDACTED]"},
		{"api_key dash", "api-key: hunter2", "api-key: [REDACTED]"},
		{"api_key compact", "apikey=hunter2", "apikey=[REDACTED]"},
		{"api_key header", "X-API-Key: hunter2", "X-API-Key: [REDACTED]"},
		{"access_key", "access_key=hunter2", "access_key=[REDACTED]"},
		{"access_key upper dash", "ACCESS-KEY: hunter2", "ACCESS-KEY: [REDACTED]"},
		{"two keys one line", "password=a token=b", "password=[REDACTED] token=[REDACTED]"},
		{"already redacted stays", "password=[REDACTED]", "password=[REDACTED]"},
		{"value ends at comma", "f(password=hunter2, user=u)", "f(password=[REDACTED], user=u)"},

		// authorization
		{"bearer", "Authorization: Bearer eyJhbGciOi.x.y", "Authorization: Bearer [REDACTED]"},
		{"basic", "authorization: Basic dXNlcjpwYXNz", "authorization: Basic [REDACTED]"},
		{"proxy authorization", "Proxy-Authorization: bearer abc", "Proxy-Authorization: bearer [REDACTED]"},
		{"authorization json", `"Authorization": "Bearer abc"`, `"Authorization": "Bearer [REDACTED]"`},
		{"authorization no scheme", "Authorization: abc", "Authorization: [REDACTED]"},
		{"authorization empty", "Authorization: ", "Authorization: "},

		// cookie
		{"cookie header", "Cookie: session=abc123; csrftoken=xyz", "Cookie: [REDACTED]"},
		{"set cookie", "Set-Cookie: sid=abc; Path=/; HttpOnly", "Set-Cookie: [REDACTED]"},
		{"cookie json", `"Cookie": "sid=abc", "Accept": "text/html"`, `"Cookie": "[REDACTED]", "Accept": "text/html"`},
		{"cookie count not a key", "cookie_count: 3", "cookie_count: 3"},
		{"cookies plural not a key", "cookies: 3", "cookies: 3"},

		// url credentials
		{"url mysql", "mysql://root:hunter2@db.example.com:3306/app", "mysql://root:[REDACTED]@db.example.com:3306/app"},
		{"url https", "https://bob:hunter2@example.com/", "https://bob:[REDACTED]@example.com/"},
		{"url no password", "https://bob@example.com/", "https://bob@example.com/"},
		{"url empty user", "redis://:hunter2@cache:6379", "redis://:[REDACTED]@cache:6379"},
		{"url password with at", "https://bob:p@ss@example.com", "https://bob:[REDACTED]@example.com"},
		{"url scheme with plus", "mongodb+srv://u:p@cluster.mongodb.net/", "mongodb+srv://u:[REDACTED]@cluster.mongodb.net/"},
		{"host port not credentials", "http://example.com:8080/x", "http://example.com:8080/x"},

		// pem
		{"pem full block", "key:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEow\nMIIB\n-----END RSA PRIVATE KEY-----\nafter", "key:\n[REDACTED]\nafter"},
		{"pem openssh", "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNza\n-----END OPENSSH PRIVATE KEY-----", "[REDACTED]"},
		{"pem truncated", "log\n-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAA\nmorekeydata0123456789\nnext line", "log\n[REDACTED]\nnext line"},
		{"pem header only", "-----BEGIN EC PRIVATE KEY-----", "[REDACTED]"},
		{"public key untouched", "-----BEGIN PUBLIC KEY-----\nMIIBIjAN\n-----END PUBLIC KEY-----", "-----BEGIN PUBLIC KEY-----\nMIIBIjAN\n-----END PUBLIC KEY-----"},
		{"certificate untouched", "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----", "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"},

		// prompt lines
		{"prompt password", "Password: hunter2", "Password: [REDACTED]"},
		{"prompt bare", "user@host's password: ", "user@host's password: "},
		{"prompt verification code", "Verification code: 123456", "Verification code: [REDACTED]"},
		{"prompt verification case", "Verification Code: 123456", "Verification Code: [REDACTED]"},
		{"sudo prompt untouched", "[sudo] password for bob: ", "[sudo] password for bob: "},
		{"prompt json", `"line": "Password: hunter2", "n": 1`, `"line": "Password: [REDACTED]", "n": 1`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.Text(tc.in); got != tc.want {
				t.Errorf("Text(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestText_NoSecretsUnchanged(t *testing.T) {
	r := New()
	in := "2026-12-28T10:00:00Z INFO connected to db-1 as deploy; exit 0 in 1.2s\nls -la /srv/app"
	if got := r.Text(in); got != in {
		t.Errorf("expected unchanged text, got %q", got)
	}
}

func TestText_KeepPrefix(t *testing.T) {
	tests := []struct {
		name string
		rule Rule
		in   string
		want string
	}{
		{"keeps leading chars", Rule{Name: "acct", Pattern: regexp.MustCompile(`account=(\d{12})`), Keep: 4}, "account=123456789012", "account=1234[REDACTED]"},
		{"capped at half", Rule{Name: "acct", Pattern: regexp.MustCompile(`account=(\d{6})`), Keep: 4}, "account=123456", "account=123[REDACTED]"},
		{"keep covers whole value", Rule{Name: "acct", Pattern: regexp.MustCompile(`account=(\d{4})`), Keep: 4}, "account=1234", "account=[REDACTED]"},
		{"short value never kept", Rule{Name: "acct", Pattern: regexp.MustCompile(`account=(\d{3})`), Keep: 1}, "account=123", "account=[REDACTED]"},
		{"no capturing group whole match", Rule{Name: "aws", Pattern: regexp.MustCompile(`AKIA[0-9A-Z]{16}`)}, "key AKIA1234567890ABCDEF here", "key [REDACTED] here"},
		{"group 1 is the secret", Rule{Name: "nested", Pattern: regexp.MustCompile(`(a)(b)`)}, "ab", "[REDACTED]b"},
		{"group 1 unmatched is skipped", Rule{Name: "opt", Pattern: regexp.MustCompile(`x-(y)?`)}, "x- x-y", "x- x-[REDACTED]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := New(WithExtraRules(tc.rule))
			if got := r.Text(tc.in); got != tc.want {
				t.Errorf("Text(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestText_ExtraRuleOverridesDefaultByName(t *testing.T) {
	r := New(WithExtraRules(Rule{Name: "token", Pattern: regexp.MustCompile(`token=(\d+)`), Keep: 1}))
	if got, want := r.Text("token=123456"), "token=1[REDACTED]"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := r.Text("token=abc"), "token=abc"; got != want {
		t.Errorf("default token rule should be replaced, got %q, want %q", got, want)
	}
	if got, want := r.Text("password=abc"), "password=[REDACTED]"; got != want {
		t.Errorf("other defaults must stay, got %q, want %q", got, want)
	}
}

func TestText_DisabledRules(t *testing.T) {
	r := New(WithDisabled("pwd", "nonexistent-rule"))
	if got, want := r.Text("pwd=/home/user"), "pwd=/home/user"; got != want {
		t.Errorf("pwd should be disabled, got %q", got)
	}
	if got, want := r.Text("password=abc"), "password=[REDACTED]"; got != want {
		t.Errorf("password must stay enabled, got %q", got)
	}
	r2 := New(WithDisabled("pem_private_key"))
	if got, want := r2.Text("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----"), "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----"; got != want {
		t.Errorf("pem should be disabled, got %q", got)
	}
}

func TestText_Placeholder(t *testing.T) {
	r := New(WithPlaceholder("***"))
	if got, want := r.Text("password=hunter2"), "password=***"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	r2 := New(WithPlaceholder(""))
	if got, want := r2.Text("password=hunter2"), "password=[REDACTED]"; got != want {
		t.Errorf("empty placeholder must fall back to default, got %q", got)
	}
}

func TestBytes(t *testing.T) {
	r := New()
	in := []byte("password=hunter2\ntoken=abc")
	got := r.Bytes(in)
	if want := []byte("password=[REDACTED]\ntoken=[REDACTED]"); string(got) != string(want) {
		t.Errorf("Bytes = %q, want %q", got, want)
	}
	if string(in) != "password=hunter2\ntoken=abc" {
		t.Errorf("input slice was modified: %q", in)
	}
	clean := []byte("nothing here")
	if got := r.Bytes(clean); string(got) != "nothing here" {
		t.Errorf("clean bytes changed: %q", got)
	}
}

func TestText_Idempotent(t *testing.T) {
	r := New(WithSecrets(mustSet(t, "S3ntinel!xyz")))
	in := "password=S3ntinel!xyz url https://bob:p@ss@example.com/ Authorization: Bearer abc.def\nPassword: hunter2"
	once := r.Text(in)
	if twice := r.Text(once); twice != once {
		t.Errorf("redaction is not idempotent:\n once %q\ntwice %q", once, twice)
	}
}

func TestContainsSecret(t *testing.T) {
	set := NewSecretSet()
	set.Add("S3ntinel!xyz")
	r := New(WithSecrets(set))
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"literal", "hello S3ntinel!xyz", true},
		{"literal embedded", "token=S3ntinel!xyz!", true},
		{"pattern password", "password=hunter2", true},
		{"pattern bearer", "Authorization: Bearer x", true},
		{"pattern url", "mysql://u:p@h", true},
		{"pattern pem", "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----", true},
		{"clean", "all good, exit 0", false},
		{"empty", "", false},
		{"redacted output is clean", "password=[REDACTED] url https://u:[REDACTED]@h", false},
		{"prompt without value", "bob@host's password: ", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.ContainsSecret(tc.in); got != tc.want {
				t.Errorf("ContainsSecret(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestNew_InvalidRulesPanic(t *testing.T) {
	for name, opt := range map[string]Option{
		"nil pattern": WithExtraRules(Rule{Name: "x"}),
		"empty name":  WithExtraRules(Rule{Name: "", Pattern: regexp.MustCompile("a")}),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("expected panic for %s", name)
				}
			}()
			_ = New(opt)
		})
	}
}

func TestSecretSet_AddAndShare(t *testing.T) {
	set := NewSecretSet()
	if set.Len() != 0 {
		t.Fatalf("fresh set Len = %d", set.Len())
	}
	set.Add("", "", "  ")
	if set.Len() != 0 {
		t.Errorf("blank secrets must be ignored, Len = %d", set.Len())
	}
	set.Add("S3ntinel!xyz", "S3ntinel!xyz")
	if set.Len() != 1 {
		t.Errorf("duplicates must be ignored, Len = %d", set.Len())
	}
	r := New(WithSecrets(set))
	// Added after New: the redactor must see later additions.
	set.Add("later-secret")
	got := r.Text("x S3ntinel!xyz y later-secret")
	if want := "x [REDACTED] y [REDACTED]"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestText_SecretSetEncodings(t *testing.T) {
	const secret = `p@ss:"word\q`
	r := New(WithSecrets(mustSet(t, secret)))
	jsonForm, err := json.Marshal(secret)
	if err != nil {
		t.Fatal(err)
	}
	encodings := map[string]string{
		"raw":              secret,
		"json escaped":     strings.Trim(string(jsonForm), `"`),
		"url query escape": url.QueryEscape(secret),
		"url path escape":  url.PathEscape(secret),
		"base64 std":       base64.StdEncoding.EncodeToString([]byte(secret)),
		"base64 url":       base64.URLEncoding.EncodeToString([]byte(secret)),
		"base64 raw std":   base64.RawStdEncoding.EncodeToString([]byte(secret)),
	}
	for name, enc := range encodings {
		t.Run(name, func(t *testing.T) {
			if enc == secret && name != "raw" {
				t.Fatalf("test fixture: %s encoding equals the raw secret", name)
			}
			in := "value=" + enc + " end"
			got := r.Text(in)
			if strings.Contains(got, enc) {
				t.Errorf("encoded secret survived: %q", got)
			}
			if !strings.Contains(got, "[REDACTED]") {
				t.Errorf("expected a placeholder in %q", got)
			}
		})
	}
}

func TestSecretSet_ShortSecretsSkipVariants(t *testing.T) {
	set := NewSecretSet()
	set.Add("ab")
	r := New(WithSecrets(set))
	// base64("ab") = "YWI=" must not be treated as the secret.
	if r.ContainsSecret("YWI=") {
		t.Error("variants of short secrets must not be added")
	}
	if !r.ContainsSecret("ab") {
		t.Error("the literal short secret must still be detected")
	}
}

func TestRedactor_ConcurrentUse(t *testing.T) {
	set := NewSecretSet()
	set.Add("S3ntinel!xyz")
	r := New(WithSecrets(set))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			set.Add("dyn-secret-" + string(rune('a'+i)))
		}(i)
		go func() {
			defer wg.Done()
			if out := r.Text("password=S3ntinel!xyz"); strings.Contains(out, "S3ntinel") {
				t.Error("secret leaked")
			}
		}()
	}
	wg.Wait()
}

func mustSet(t *testing.T, secrets ...string) *SecretSet {
	t.Helper()
	s := NewSecretSet()
	s.Add(secrets...)
	return s
}
