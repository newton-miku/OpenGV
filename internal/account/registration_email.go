package account

import "strings"

// allowedEmailDomains lists the consumer mail providers accepted for self-service
// registration. The list is intentionally conservative: disposable, catch-all and
// corporate-only domains are excluded to keep the account namespace clean and to
// make credential-stuffing attacks expensive.
var allowedEmailDomains = map[string]struct{}{
	"qq.com": {}, "foxmail.com": {},
	"163.com": {}, "126.com": {}, "yeah.net": {},
	"sina.com": {}, "sina.cn": {},
	"sohu.com":    {},
	"gmail.com":   {},
	"outlook.com": {}, "hotmail.com": {}, "live.com": {}, "msn.com": {},
	"icloud.com": {}, "me.com": {},
	"139.com": {}, "189.cn": {}, "wo.cn": {},
	"aliyun.com": {}, "21cn.com": {},
}

// validRegistrationEmail reports whether username is a well-formed e-mail address
// at one of the allowed consumer providers.
//
// Rules:
//   - Exactly one '@', not at the first or last position.
//   - Local part: 1–64 bytes, characters [a-z0-9._-], no leading/trailing dot,
//     no consecutive dots.
//   - Domain: must be in allowedEmailDomains.
//
// The input is assumed to have already been lowercased by normalizeUsername.
func validRegistrationEmail(username string) bool {
	at := strings.IndexByte(username, '@')
	if at <= 0 || at != strings.LastIndexByte(username, '@') {
		return false // missing, leading, or multiple @
	}
	local, domain := username[:at], username[at+1:]
	if len(local) < 1 || len(local) > 64 || len(domain) == 0 {
		return false
	}
	if _, ok := allowedEmailDomains[domain]; !ok {
		return false
	}
	// local: no leading/trailing dot, no consecutive dots
	if local[0] == '.' || local[len(local)-1] == '.' || strings.Contains(local, "..") {
		return false
	}
	for i := range len(local) {
		b := local[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '.' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}
