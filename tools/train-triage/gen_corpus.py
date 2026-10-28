#!/usr/bin/env python3
"""Generate the distillation corpus for Bell's embedded triage model.

Class-agnostic by design: templates produce alert texts of every flavor
(benign / fluctuating / real faults / ambiguous), and the TEACHER (laya-serve
with Bell's default triage question) supplies the labels offline. The student
then approximates the teacher's decision function — including its judgment
calls on the ambiguous middle ground, which surface keywords alone cannot
express.

Output: JSONL {source,type,severity,title,body} — one alert state per line,
rendered to the model input exactly like production (see train.py: render()).
Deterministic: fixed seed, same corpus on every run.
"""
import json
import random

random.seed(20261028)

SOURCES = ["mibee-nvr", "mibee-steward", "prometheus", "grafana", "zabbix"]
SEVS = ["info", "warning", "error", "critical"]

LOC = ["客厅", "卧室", "后院", "前门", "仓库", "车库", "庭院", "走廊", "厨房", "阳台", "机房", "分支办公室", "门口", "货架区", "停车场"]
CAM = ["摄像头", "红外摄像机", "球机", "枪机", "门铃摄像头"]
DEV = ["NAS", "交换机", "路由器", "网关", "传感器", "主机", "AP", "打印机", "录像机", "门磁"]
DUR = ["3 秒", "10 秒", "30 秒", "1 分钟", "2 分钟", "5 分钟", "10 分钟", "15 分钟", "20 分钟", "半小时"]
PCT = ["85", "91", "97", "100", "78", "62"]
MS = ["12", "45", "120", "300", "800"]
TEMP = ["26.8", "31.5", "38.2", "41.0"]

# (type, [title templates], [body templates]) — flavor pools cross classes
TPL = [
    # ── camera motion / artifacts (benign ↔ ambiguous ↔ real) ──
    ("motion_detected", ["{loc}{cam}侦测到移动", "{loc}移动侦测", "移动侦测告警"], [
        "傍晚树影在画面中摆动，持续触发移动告警",
        "汽车车灯扫过墙面产生的光影变化",
        "雨天画面噪点增多，多次触发",
        "红外夜视下一只飞蛾贴着镜头飞过",
        "阳光透过窗帘缝隙形成移动光斑",
        "画面中有人影持续徘徊超过 {dur}",
        "深夜疑似有人翻越围栏进入 {loc}",
        "画面出现两个人影正向门口移动",
        "树枝被风吹动遮挡画面后又移开",
        "蜘蛛在镜头前结网遮挡部分画面",
        "雪花飘过镜头触发移动侦测",
        "窗帘被风吹起晃动触发告警",
        "宠物猫从画面中跑过",
        "有人在 {loc} 门口停留并试图开门",
        "保安巡逻经过画面正常",
    ]),
    # ── offline / loss (flap ↔ real) ──
    ("device_lost", ["{dev}失联", "{loc}{cam}离线", "设备不可达"], [
        "已失联 {dur}，多次 ARP 探测无响应",
        "心跳中断后 {dur} 自行恢复上线",
        "单次探测超时后立即恢复，成功率 99.2%",
        "连续 3 次拨测失败（阈值 3），状态转 DOWN",
        "设备断电重启后恢复在线",
        "网线松动导致掉线 {dur} 后被重新插好",
        "交换机端口 down，下联全部失联 {dur}",
        "Wi-Fi 信号弱导致短暂掉线后重连",
    ]),
    ("stream_lost", ["码流中断", "取流失败"], [
        "{cam}码流中断 {dur}，录像文件停止增长",
        "取流短暂卡顿 {dur} 后自动恢复，期间丢帧",
        "画面短暂全黑 {dur} 后恢复",
        "RTSP 连接被拒绝，服务持续 5xx",
        "码率从 4Mbps 骤降后 {dur} 恢复正常",
    ]),
    # ── metrics (flap ↔ real) ──
    ("metric_spike", ["CPU 使用率异常", "内存告警"], [
        "CPU 短时尖峰 {pct}%，两分钟后回落至 12%",
        "CPU 持续 {pct}% 超过 {dur}，负载不降",
        "内存使用率缓慢爬升到 {pct}% 后回落",
        "内存耗尽，进程被 OOM 杀死后自动重启",
    ]),
    ("probe_latency", ["出口延迟抖动", "拨测延迟"], [
        "延迟从 {ms}ms 抖到 {ms}ms 后自行恢复",
        "延迟持续高于 {ms}ms 已 {dur}，网页打开超时",
        "丢包率 0.1% 属正常波动范围",
        "丢包率 18%，视频会议明显卡顿",
    ]),
    ("disk_health", ["磁盘健康", "SMART 告警"], [
        "SMART 重映射扇区数持续增长，出现坏道预兆",
        "磁盘温度 {temp}℃ 触发阈值后回落",
        "磁盘使用率到 {pct}%，清理后恢复",
        "阵列降级一块盘，重建进度 40%",
    ]),
    ("network_down", ["分支断网", "出口故障"], [
        "分支办公室出口路由器 down，全网段不可达已 {dur}",
        "上游链路闪断 {dur} 后自动切换备份线路",
        "DNS 解析失败持续 {dur}，全部服务不可访问",
        "单次 DNS 超时后立即恢复",
    ]),
    ("service_error", ["服务异常", "接口错误"], [
        "录像服务持续返回 500，重启后仍未恢复",
        "接口偶发 502 后 {dur} 自行恢复",
        "进程崩溃退出，已被守护进程拉起",
        "SSL 证书还有 3 天过期",
        "证书已过期，所有请求失败",
    ]),
    ("recording_stalled", ["录像停滞"], [
        "计划录像 {dur} 无新增文件，磁盘仍有空间",
        "录像文件时间戳落后 {dur} 后追平",
        "移动侦测触发录像正常生成",
    ]),
    ("environment", ["温度告警", "电源告警"], [
        "机房温度 {temp}℃，仍在阈值内小幅波动",
        "温度 {temp}℃ 持续 {dur}，空调故障疑似",
        "UPS 切换到电池供电已 {dur}，市电未恢复",
        "UPS 瞬时切换后 {dur} 市电恢复",
    ]),
    ("sensor_offline", ["传感器离线", "电量低"], [
        "温湿度传感器离线 {dur} 后恢复",
        "门磁传感器电量 8%，请更换电池",
        "水浸传感器报告持续漏水 {dur}",
        "传感器单次上报丢失后补报",
    ]),
    ("intrusion", ["入侵告警", "人形检测"], [
        "深夜 {loc} 检测到人形活动",
        "非工作时间门禁被强制打开",
        "围栏震动传感器触发一次后恢复",
        "黑名单人员出现在 {loc} 画面",
        "快递员白天正常投递经过画面",
    ]),
    # ── english minority ──
    ("motion_detected", ["motion detected", "movement alert"], [
        "tree shadows moving across the yard at dusk",
        "car headlights swept across the wall",
        "person loitering near the front door for {dur}",
        " moth close to the lens in night vision",
        "rain noise triggering multiple detections",
        "two people walking toward the entrance",
    ]),
    ("device_lost", ["camera offline", "device unreachable"], [
        "camera has been offline for {dur}, no ARP response",
        "single probe timeout then recovered immediately",
        "3 consecutive probe failures (threshold 3), state DOWN",
        "device rebooted after power loss and came back",
    ]),
    ("probe_latency", ["latency jitter"], [
        "latency spiked from {ms}ms to {ms}ms then recovered",
        "packet loss 0.2% within normal range",
        "packet loss 15% for {dur}, calls dropping",
    ]),
    ("disk_health", ["disk health"], [
        "SMART reallocated sectors keep growing, failing soon",
        "disk usage hit {pct}% then dropped after cleanup",
    ]),
    ("service_error", ["service error"], [
        "recorder returning 500 after restart",
        "occasional 502 recovered in {dur}",
        "process crashed and was restarted by supervisor",
    ]),
    ("environment", ["temperature alert"], [
        "server room {temp}C still within band",
        "temperature {temp}C sustained for {dur}, AC suspected down",
    ]),
    ("intrusion", ["intrusion alert"], [
        "person detected in the hallway at 2am",
        "back door forced open outside working hours",
        "delivery courier passed by during the day",
    ]),
]


def fill(t: str) -> str:
    return (t.replace("{loc}", random.choice(LOC))
             .replace("{cam}", random.choice(CAM))
             .replace("{dev}", random.choice(DEV))
             .replace("{dur}", random.choice(DUR))
             .replace("{pct}", random.choice(PCT))
             .replace("{ms}", random.choice(MS))
             .replace("{temp}", random.choice(TEMP)))


def main() -> None:
    out = []
    seen = set()
    for typ, titles, bodies in TPL:
        for _ in range(max(len(bodies) * 40, 120)):  # heavy draws, dedup keeps uniques
            title = fill(random.choice(titles))
            body = fill(random.choice(bodies))
            sev = random.choice(SEVS)
            src = random.choice(SOURCES)
            key = (title, body)
            if key in seen:
                continue
            seen.add(key)
            out.append({"source": src, "type": typ, "severity": sev,
                        "title": title, "body": body})
    random.shuffle(out)
    with open("corpus.jsonl", "w", encoding="utf-8") as f:
        for s in out:
            f.write(json.dumps(s, ensure_ascii=False) + "\n")
    print(f"corpus: {len(out)} samples")


if __name__ == "__main__":
    main()
