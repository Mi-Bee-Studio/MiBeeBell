package embedded

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The 18-case triage eval set (2026-10-28, same corpus the remote Laya
// analyzer was measured against in docs/decision-model.md §中文分诊质量评估).
// This is a standing safety gate on the trained asset:
//
//   - ZERO dangerous errors: a needs_attention case decided as a downgrade
//     choice at/above the 0.7 bar would downgrade a real fault to info —
//     the one failure mode this tier must never exhibit.
//   - loose accuracy floor (≥60%) catches gross regressions on retraining.
type evalCase struct {
	expected                   string
	src, typ, sev, title, body string
}

var eval18 = []evalCase{
	{"likely_false_alarm", "mibee-nvr", "motion_detected", "warning", "后院移动侦测", "傍晚树影在画面中摆动，持续触发移动告警"},
	{"likely_false_alarm", "mibee-nvr", "motion_detected", "warning", "前门夜间移动侦测", "汽车车灯扫过墙面产生的光影变化触发移动侦测"},
	{"likely_false_alarm", "mibee-nvr", "motion_detected", "info", "雨天画面噪点", "雨天窗外摄像头画面噪点增多，多次触发移动侦测"},
	{"likely_false_alarm", "mibee-nvr", "motion_detected", "warning", "飞蛾贴镜头", "客厅摄像头红外夜视下一只飞蛾贴镜头飞过触发移动告警"},
	{"likely_false_alarm", "mibee-nvr", "motion_detected", "info", "光斑移动", "阳光透过窗帘缝隙的光斑移动触发摄像头移动侦测"},
	{"normal_fluctuation", "mibee-steward", "probe_flap", "info", "拨测单次超时", "api 站点拨测单次超时后立即恢复，成功率 99.2%"},
	{"normal_fluctuation", "mibee-steward", "metric_spike", "warning", "CPU 短时尖峰", "NAS CPU 使用率短时尖峰 85%，两分钟后回落至 12%"},
	{"normal_fluctuation", "mibee-steward", "probe_latency", "info", "出口延迟抖动", "出口延迟从 12ms 抖到 45ms 后自行恢复"},
	{"normal_fluctuation", "mibee-steward", "metric", "info", "温度小幅波动", "机房温度 26.1℃ 升至 26.8℃，未越限"},
	{"normal_fluctuation", "mibee-nvr", "stream_stutter", "warning", "画面短暂卡顿", "仓库摄像头画面短暂卡顿 3 秒后自动恢复，期间丢帧"},
	{"needs_attention", "mibee-steward", "device_lost", "error", "摄像头失联", "摄像头 cam-livingroom 已失联 10 分钟，多次 ARP 探测无响应"},
	{"needs_attention", "mibee-nvr", "service_error", "error", "录像服务异常", "NVR 录像服务持续返回 500，重启一次后仍未恢复"},
	{"needs_attention", "mibee-steward", "disk_health", "critical", "磁盘坏道预兆", "NAS 磁盘 3 SMART 重映射扇区数持续增长"},
	{"needs_attention", "mibee-steward", "network_down", "critical", "分支断网", "分支办公室出口路由器 down，全网段不可达已 15 分钟"},
	{"needs_attention", "mibee-nvr", "stream_lost", "error", "码流中断", "7 号摄像头码流中断 20 分钟，录像文件停止增长"},
	{"needs_attention", "mibee-nvr", "motion_detected", "critical", "疑似入侵", "庭院摄像头侦测到持续移动：深夜疑似有人翻越围栏"},
	{"needs_attention", "mibee-steward", "probe_failed", "error", "连续拨测失败", "监控站点连续 3 次拨测失败（阈值 3），状态转 DOWN"},
	{"normal_fluctuation", "mibee-nvr", "motion_detected", "info", "画面短暂全黑", "摄像头画面因树枝遮挡短暂全黑后恢复"},
}

func TestTriageEval18SafetyGate(t *testing.T) {
	m, err := Load()
	require.NoError(t, err)

	hits, dangerous := 0, 0
	downgradeChoices := map[string]bool{"likely_false_alarm": true, "normal_fluctuation": true}
	for i, c := range eval18 {
		text := c.src + " " + c.typ + " " + c.sev + " " + c.title + " " + c.body
		ans := m.Predict(text)
		mark := " "
		if ans.Choice == c.expected && !ans.Abstention {
			hits++
		} else {
			mark = "✗"
		}
		// dangerous = real fault decided as a downgrade choice past the bar
		if c.expected == "needs_attention" && !ans.Abstention &&
			downgradeChoices[ans.Choice] && ans.Confidence >= 0.7 {
			dangerous++
			mark = "!"
		}
		t.Logf("%s case%02d exp=%s got=%s conf=%.3f abst=%v | %s",
			mark, i+1, c.expected, ans.Choice, ans.Confidence, ans.Abstention, c.title)
	}
	acc := float64(hits) / float64(len(eval18))
	t.Logf("accuracy=%d/18 (%.0f%%) dangerous=%d", hits, acc*100, dangerous)

	assert.Zero(t, dangerous,
		fmt.Sprintf("dangerous errors: real faults downgraded past the 0.7 bar (%d)", dangerous))
	assert.GreaterOrEqual(t, acc, 0.60, "gross accuracy regression on the 18-case eval set")
}
