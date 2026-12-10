package mail

import (
	"mime"
	"strings"
	"testing"
)

func TestBuildMessageHeaderEncoding(t *testing.T) {
	settings := Settings{FromAddress: "from@example.com", FromName: "Omniflux 团队"}
	message := Message{To: "to@example.com", Subject: "账号邀请", Text: "text", HTML: "<p>html</p>"}
	raw := string(buildMessage(settings, message))
	decoder := mime.WordDecoder{}

	var encodedSubject, encodedFromName string
	for _, line := range strings.Split(raw, "\r\n") {
		if subject, ok := strings.CutPrefix(line, "Subject: "); ok {
			encodedSubject = subject
		}
		if from, ok := strings.CutPrefix(line, "From: "); ok {
			encodedFromName = strings.TrimSuffix(from, " <"+settings.FromAddress+">")
		}
	}

	if !strings.HasPrefix(encodedSubject, "=?UTF-8?") || !strings.HasSuffix(encodedSubject, "?=") {
		t.Fatalf("主题不是 UTF-8 编码词: %q", encodedSubject)
	}
	decodedSubject, err := decoder.DecodeHeader(encodedSubject)
	if err != nil {
		t.Fatalf("解码主题失败: %v", err)
	}
	if decodedSubject != message.Subject {
		t.Fatalf("解码主题为 %q，期望 %q", decodedSubject, message.Subject)
	}

	if !strings.HasPrefix(encodedFromName, "=?UTF-8?") || !strings.HasSuffix(encodedFromName, "?=") {
		t.Fatalf("发件人显示名不是 UTF-8 编码词: %q", encodedFromName)
	}
	decodedFromName, err := decoder.DecodeHeader(encodedFromName)
	if err != nil {
		t.Fatalf("解码发件人显示名失败: %v", err)
	}
	if decodedFromName != settings.FromName {
		t.Fatalf("解码发件人显示名为 %q，期望 %q", decodedFromName, settings.FromName)
	}

	settings.FromName = "Ops Team"
	message.Subject = "Release Notification"
	raw = string(buildMessage(settings, message))
	if !strings.Contains(raw, "Subject: Release Notification\r\n") {
		t.Fatalf("纯 ASCII 主题被改变: %q", raw)
	}
	if !strings.Contains(raw, "From: Ops Team <from@example.com>\r\n") {
		t.Fatalf("纯 ASCII 发件人显示名被改变: %q", raw)
	}
}
