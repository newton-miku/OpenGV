package proto

import "testing"

// TestCtrlSvcDataIsBidirectional 验证 56 号消息同时属于控制器→主机与主机→控制器
// 的分类，否则会在分发处被当作未知消息丢弃。
func TestCtrlSvcDataIsBidirectional(t *testing.T) {
	if CtrlSvcData != 56 {
		t.Fatalf("CtrlSvcData = %d, want 56", CtrlSvcData)
	}
	if !ToolClientControl(CtrlSvcData) {
		t.Fatal("ToolClientControl(CtrlSvcData) = false，控制器发来的文件传输分片会被丢弃")
	}
	if !ToolHostControl(CtrlSvcData) {
		t.Fatal("ToolHostControl(CtrlSvcData) = false，主机回发的文件传输分片会被丢弃")
	}
	if WatchClientControl(CtrlSvcData) || WatchHostControl(CtrlSvcData) {
		t.Fatal("CtrlSvcData 不应进入只读旁观白名单")
	}
}
