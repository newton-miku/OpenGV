package desktopui

import "strings"

// parseAssistanceShare recognizes only a nine-digit ID or the labelled lines
// of an OpenGV share. A link is not a desktop address and is never opened.
func parseAssistanceShare(raw string) (id, code string, ok bool) {
	if len(raw) == 0 || len(raw) > 2048 {
		return "", "", false
	}
	raw = strings.TrimSpace(raw)
	if !strings.ContainsAny(raw, "\r\n") {
		id = assistID(raw)
		return id, "", id != ""
	}
	first, body, found := strings.Cut(raw, "\n")
	if !found || !strings.HasPrefix(first, "【OpenGV】") {
		return "", "", false
	}
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "设备ID："):
			if id != "" {
				return "", "", false
			}
			id = assistID(strings.TrimPrefix(line, "设备ID："))
			if id == "" {
				return "", "", false
			}
		case strings.HasPrefix(line, "设备验证码："):
			if code != "" {
				return "", "", false
			}
			code = strings.TrimPrefix(line, "设备验证码：")
			// Device-ID temporary passwords are 8 alphanumeric characters (case-insensitive).
			if len(code) != 8 || strings.Trim(strings.ToUpper(code), "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
				return "", "", false
			}
		case line == "", strings.HasPrefix(line, "点击链接可直接发起远程协助："):
			// Do not parse or follow untrusted URLs.
		default:
			return "", "", false
		}
	}
	return id, code, id != ""
}

func (a *App) pasteAssistance(text string) {
	a.DismissAssistancePartner() // Never reuse a secret from an earlier clipboard or window.
	id, code, ok := parseAssistanceShare(text)
	if !ok {
		a.assistStatus = "未识别到设备 ID。请粘贴完整的 OpenGV 协助信息，或手动输入 9 位设备 ID。"
		return
	}
	a.RemotePartnerID = id
	if code != "" {
		a.partnerPaste = pastedPartnerCode{partnerBinding: a.partnerBinding(), code: code}
	}
	a.assistStatus = "已填写伙伴设备，请核对后点击「连接」。"
}
