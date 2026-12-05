package mifit

import (
	"os"
	"testing"
	"time"
)

// 需要真实网络的联调用例：RUN_LIVE=1 go test ./internal/mifit -run TestLiveQRStart -v
func TestLiveQRStart(t *testing.T) {
	if os.Getenv("RUN_LIVE") != "1" {
		t.Skip("需要 RUN_LIVE=1")
	}
	qr, err := StartQRLogin("cn")
	if err != nil {
		t.Fatalf("StartQRLogin 失败: %v", err)
	}
	defer qr.Stop()

	if len(qr.PNG()) < 500 {
		t.Fatalf("二维码图片异常，仅 %d 字节", len(qr.PNG()))
	}
	t.Logf("二维码 PNG %d 字节，登录链接 %s", len(qr.PNG()), func() string {
		_, _, _, u := qr.State()
		return u
	}())

	time.Sleep(3 * time.Second)
	status, msg, _, _ := qr.State()
	t.Logf("3 秒后状态: %s (%s)", status, msg)
	if status != QRWaiting && status != QRScanned {
		t.Fatalf("未扫码时应为等待状态，实际 %s: %s", status, msg)
	}
}
