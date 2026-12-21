package notification

import (
	"path/filepath"
	"testing"
)

func TestIndependentInstallerSelection(t *testing.T) {
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/isolated/dingtalk.sock")
	ding := installSelection{"thingspanel.dingtalk", "1.0.1"}
	sms := installSelection{"thingspanel.aliyunsms", "1.0.2"}
	if installerSocket(ding) != "/isolated/dingtalk.sock" || installerSocket(sms) != filepath.FromSlash("/isolated/aliyunsms.sock") {
		t.Fatal("installer isolation failed")
	}
	if !validInstallSelection(sms) || validInstallSelection(installSelection{"thingspanel.aliyunsms", "1.0.0"}) {
		t.Fatal("release allowlist failed")
	}
	if !validInstalledOrigin(sms, "https://notification-aliyunsms:5443") || validInstalledOrigin(sms, "https://notification-dingtalk:5443") || validInstalledOrigin(ding, "https://notification-aliyunsms:5443") {
		t.Fatal("origin isolation failed")
	}
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "")
	if installerSocket(sms) != "" {
		t.Fatal("missing configuration must stay unavailable")
	}
}

func TestVoiceInstallerIsolation(t *testing.T) {
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/isolated/dingtalk.sock")
	voice := installSelection{"thingspanel.aliyunvoice", "1.0.0"}
	if !validInstallSelection(voice) || !validRemoval(voice) || installerSocket(voice) != filepath.FromSlash("/isolated/aliyunvoice.sock") {
		t.Fatal("voice release unavailable")
	}
	if !validInstalledOrigin(voice, "https://notification-aliyunvoice:5443") || validInstalledOrigin(voice, "https://notification-aliyunsms:5443") {
		t.Fatal("voice origin isolation failed")
	}
	if validInstallSelection(installSelection{"thingspanel.aliyunvoice", "1.0.1"}) {
		t.Fatal("unpublished voice release allowed")
	}
}

func TestWeComInstallerIsolation(t *testing.T) {
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/isolated/dingtalk.sock")
	wecom := installSelection{"thingspanel.wecom", "1.0.0"}
	if !validInstallSelection(wecom) || !validRemoval(wecom) || installerSocket(wecom) != filepath.FromSlash("/isolated/wecom.sock") {
		t.Fatal("wecom release unavailable")
	}
	if !validInstalledOrigin(wecom, "https://notification-wecom:5443") || validInstalledOrigin(wecom, "https://notification-aliyunsms:5443") {
		t.Fatal("wecom origin isolation failed")
	}
	if validInstallSelection(installSelection{"thingspanel.wecom", "1.0.1"}) {
		t.Fatal("unpublished wecom release allowed")
	}
}
