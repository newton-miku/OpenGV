package account

// captcha.go implements Aliyun CAPTCHA 2.0 (VerifyIntelligentCaptcha) server-side
// token verification using the ACS3-HMAC-SHA256 request signing scheme.
// See: https://help.aliyun.com/zh/captcha/captcha2-0/user-guide/server-integration

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// CaptchaConfig holds the Aliyun ESA Captcha credentials that the account
// server uses to verify self-registration tokens.
type CaptchaConfig struct {
	// SceneID is the scene identifier from https://esa.console.aliyun.com/captcha/configuration.
	SceneID string
	// AccessKeyID and AccessKeySecret are the Aliyun RAM credentials with captcha:VerifyIntelligentCaptcha permission.
	AccessKeyID     string
	AccessKeySecret string
	// Endpoint defaults to captcha.cn-shanghai.aliyuncs.com when empty.
	Endpoint string
}

// verifyCaptcha calls the Aliyun CAPTCHA 2.0 VerifyIntelligentCaptcha API and
// returns nil if the token is valid, or a descriptive error otherwise.
// It uses the ACS3-HMAC-SHA256 signing algorithm (API version 2023-03-05).
func verifyCaptcha(cfg CaptchaConfig, token string) error {
	if token == "" {
		return fmt.Errorf("captcha: token is required")
	}
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = "captcha.cn-shanghai.aliyuncs.com"
	}

	// Build request body (application/x-www-form-urlencoded).
	body := "Action=VerifyIntelligentCaptcha&Version=2023-03-05" +
		"&CaptchaVerifyParam=" + percentEncode(token) +
		"&SceneId=" + percentEncode(cfg.SceneID)
	bodyBytes := []byte(body)

	// Canonical headers (sorted: host, x-acs-content-sha256, x-acs-date).
	now := time.Now().UTC().Format("20060102T150405Z")
	contentHash := sha256Hex(bodyBytes)
	canonicalHeaders := "content-type:application/x-www-form-urlencoded\n" +
		"host:" + endpoint + "\n" +
		"x-acs-content-sha256:" + contentHash + "\n" +
		"x-acs-date:" + now + "\n"
	signedHeaders := "content-type;host;x-acs-content-sha256;x-acs-date"

	// Canonical request.
	canonicalRequest := strings.Join([]string{
		"POST",
		"/",
		"",
		canonicalHeaders,
		signedHeaders,
		contentHash,
	}, "\n")

	// String to sign.
	hashedCR := sha256Hex([]byte(canonicalRequest))
	date := now[:8]
	credentialScope := date + "/aliyun_v4_request"
	stringToSign := "ACS3-HMAC-SHA256\n" + hashedCR

	// Signing key: HMAC-SHA256 chain.
	signingKey := hmacSHA256([]byte("aliyun_v4"+cfg.AccessKeySecret), []byte(date))
	signingKey = hmacSHA256(signingKey, []byte("aliyun_v4_request"))
	signature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))

	authorization := fmt.Sprintf(
		"ACS3-HMAC-SHA256 Credential=%s/%s,SignedHeaders=%s,Signature=%s",
		cfg.AccessKeyID, credentialScope, signedHeaders, signature,
	)

	req, err := http.NewRequest(http.MethodPost, "https://"+endpoint+"/", bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("captcha: build request: %w", err)
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("x-acs-content-sha256", contentHash)
	req.Header.Set("x-acs-date", now)

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("captcha: request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return fmt.Errorf("captcha: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("captcha: upstream HTTP %d: %.200s", resp.StatusCode, raw)
	}

	var out struct {
		Result struct {
			VerifyResult bool   `json:"VerifyResult"`
			VerifyCode   string `json:"VerifyCode"`
		} `json:"Result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("captcha: parse response: %w", err)
	}
	if !out.Result.VerifyResult {
		return fmt.Errorf("captcha: verification failed (code: %s)", out.Result.VerifyCode)
	}
	return nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

// percentEncode escapes a string for use as a query/body parameter value,
// following RFC 3986 unreserved characters. Only alphanumerics and -._~ are left unescaped.
func percentEncode(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			sb.WriteByte(c)
		default:
			sb.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return sb.String()
}
