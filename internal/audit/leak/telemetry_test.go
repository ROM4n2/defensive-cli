package leak

import (
	"strings"
	"testing"
)

func TestSanitizeTelemetryDetailRedactsSecretsAndHostPaths(t *testing.T) {
	secret := "sk-" + strings.Repeat("Z", 32)
	pemBegin := "-----" + "BEGIN RSA PRIVATE KEY-----"
	pemEnd := "-----" + "END RSA PRIVATE KEY-----"
	posixAlice := "/Users/" + "alice/private/repo"
	winAlice := "C:\\" + "Users\\alice\\work\\file.go"
	tmpBuild := "/tmp/" + "build-42"
	winDrive := "D:/" + "Code/secret-app"
	fileURI := "file://" + "/etc/passwd"

	raw := "failed at " + posixAlice + " and " + winAlice + "\n" +
		"token=" + secret + "\n" +
		pemBegin + "\n" +
		"synthetic-private-body\n" +
		pemEnd + "\n" +
		"also " + tmpBuild + " and " + winDrive + " and " + fileURI + "\n" +
		"keep internal/run and impact:1/4"

	got := SanitizeTelemetryDetail(raw)
	for _, banned := range []string{
		secret,
		"synthetic-private-body",
		"BEGIN RSA " + "PRIVATE KEY",
		posixAlice,
		winAlice,
		tmpBuild,
		winDrive,
		fileURI,
		"\n",
	} {
		if strings.Contains(got, banned) {
			t.Errorf("sanitized detail leaked %q: %q", banned, got)
		}
	}
	for _, keep := range []string{"[REDACTED:", "<path>", "internal/run", "impact:1/4"} {
		if !strings.Contains(got, keep) {
			t.Errorf("sanitized detail missing %q: %q", keep, got)
		}
	}
}

func TestSanitizeTelemetryDetailHandlesDelimitersAndPreservesURLs(t *testing.T) {
	bracketPath := "/Users/" + "alice/private-repo/file.go"
	tickPath := "/Users/" + "alice/private-repo"
	commaPath := "/home/" + "bob/secret"
	cases := []struct {
		name string
		in   string
		ban  string
		want string
	}{
		{
			name: "bracketed posix path",
			in:   "open [" + bracketPath + "]: permission denied",
			ban:  bracketPath,
			want: "open [<path>]: permission denied",
		},
		{
			name: "backticked posix path",
			in:   "failed in `" + tickPath + "`",
			ban:  tickPath,
			want: "failed in `<path>`",
		},
		{
			name: "comma-separated posix path",
			in:   "paths=a," + commaPath,
			ban:  commaPath,
			want: "paths=a,<path>",
		},
		{
			name: "https url preserved",
			in:   "see https://example.com/a and http://localhost:8080/health",
			ban:  "<path>",
			want: "see https://example.com/a and http://localhost:8080/health",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeTelemetryDetail(tc.in)
			if strings.Contains(got, tc.ban) {
				t.Fatalf("got %q unexpectedly contained %q", got, tc.ban)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
