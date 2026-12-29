package termx

import "testing"

func TestCovMid2TermxStripChildSetpgidNoise(t *testing.T) {
	const noise = "bash: child setpgid (123 to 124): Operation not permitted"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"no marker", "hello\nworld\n", "hello\nworld\n"},
		{"leading noise", noise + "\necho ok\n", "echo ok\n"},
		{"middle noise", "before\n" + noise + "\nafter\n", "before\nafter\n"},
		{"crlf noise", noise + "\r\nafter\n", "after\n"},
		{"unterminated tail kept", noise + "\nno-newline", "no-newline"},
		{"non-matching with marker substring", "note: child setpgid (abc) happened\nok\n", "note: child setpgid (abc) happened\nok\n"},
		{"noise without trailing newline kept", "ok\n" + noise, "ok\n" + noise},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripChildSetpgidNoise(tc.in); got != tc.want {
				t.Fatalf("stripChildSetpgidNoise(%q) = %q want %q", tc.in, got, tc.want)
			}
		})
	}
}
