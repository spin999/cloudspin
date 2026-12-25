package config

import "regexp"

var (
	secretName  = regexp.MustCompile(`(?i)SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE|CREDENTIAL|API_?KEY|ACCESS_?KEY`)
	secretValue = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:AKIA|ASIA)[A-Z0-9]{16}\b|\bgh[opsur]_[A-Za-z0-9]{20,}|\bgithub_pat_|` +
		`\bsk[-_](?:live|test|proj|ant)[-_]|\bxox[abprs]-|://[^/\s:@]+:[^/\s@]+@`)
)

// LooksSecret reports whether a build variable needs confirmation. Build variables end
// up in public files, so a secret in one would be published.
func LooksSecret(name, value string) bool {
	return secretName.MatchString(name) || secretValue.MatchString(value)
}
