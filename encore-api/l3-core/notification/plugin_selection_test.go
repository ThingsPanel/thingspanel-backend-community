package notification

import "testing"

func TestIndependentInstallerSelection(t *testing.T) {
	t.Setenv("NOTIFICATION_INSTALL_SOCKET", "/isolated/dingtalk.sock")
	ding := installSelection{"thingspanel.dingtalk", "1.0.1"}
	sms := installSelection{"thingspanel.aliyunsms", "1.0.1"}
	if installerSocket(ding) != "/isolated/dingtalk.sock" || installerSocket(sms) != "/isolated/aliyunsms.sock" {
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
