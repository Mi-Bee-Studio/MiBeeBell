package subscription

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/render"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// summaryMaxLines bounds the itemized lines of a quiet-hours summary; the
// rest is counted and left to the notification center.
const summaryMaxLines = 12

type summaryText struct {
	title, titleBare, head, more string
	recovered, recoveredLine     string
	sev                          map[string]string
	src, sep                     string // source suffix format; separator before the recovered mark
}

var summaryTexts = map[string]summaryText{
	"zh-CN": {
		title: "🌙 免打扰汇总（%s）：%d 条", titleBare: "🌙 免打扰汇总：%d 条", head: "免打扰期间收到 %d 条：%s。",
		more:      "…另有 %d 条，详见通知中心。",
		recovered: "✅ 已恢复", recoveredLine: "✅ 已恢复：%s",
		sev: map[string]string{"critical": "严重", "error": "错误", "warning": "警告", "info": "信息", "resolved": "恢复"},
		src: "（%s）",
	},
	"en-US": {
		title: "🌙 Quiet hours summary (%s): %d held", titleBare: "🌙 Quiet hours summary: %d held",
		head:      "Held during quiet hours: %d — %s.",
		more:      "…and %d more in the notification center.",
		recovered: "✅ recovered", recoveredLine: "✅ recovered: %s",
		sev: map[string]string{"critical": "critical", "error": "error", "warning": "warning", "info": "info", "resolved": "recovered"},
		src: " (%s)", sep: " ",
	},
}

// BuildSummary renders the message a subscriber receives when their quiet
// hours end: counts per severity, then the held alarms (most severe first,
// a recovery folded into its alarm's line as "recovered"), then recoveries
// whose alarm reached them before the window. The severity is that of the
// worst alarm still open (info when everything recovered), so a summary
// carrying an open error is pushed like one.
func BuildSummary(s store.Subscription, held []store.HeldItem, lang string, loc *time.Location) bellapi.RenderedMessage {
	if loc == nil {
		loc = time.UTC
	}
	lang = render.NormalizeLang(lang)
	tx := summaryTexts[lang]

	var alarms []store.HeldItem
	recoveredAt := map[string]bool{} // dedup keys with a held recovery
	for _, h := range held {
		if h.Resolved {
			recoveredAt[h.DedupKey] = true
		} else {
			alarms = append(alarms, h)
		}
	}
	alarmKeys := map[string]bool{}
	for _, a := range alarms {
		alarmKeys[a.DedupKey] = true
	}

	counts := map[string]int{}
	open := ""
	for _, a := range alarms {
		counts[severityKey(a.Severity)]++
		if !recoveredAt[a.DedupKey] && bellapi.SeverityRank(a.Severity) > bellapi.SeverityRank(open) {
			open = a.Severity
		}
	}
	var orphanRecoveries []store.HeldItem
	for _, h := range held {
		if h.Resolved {
			counts["resolved"]++
			if !alarmKeys[h.DedupKey] {
				orphanRecoveries = append(orphanRecoveries, h)
			}
		}
	}
	var parts []string
	for _, k := range []string{"critical", "error", "warning", "info", "resolved"} {
		if counts[k] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", tx.sev[k], counts[k]))
		}
	}

	sort.SliceStable(alarms, func(i, j int) bool {
		ri, rj := bellapi.SeverityRank(alarms[i].Severity), bellapi.SeverityRank(alarms[j].Severity)
		if ri != rj {
			return ri > rj
		}
		return alarms[i].CreatedAt.Before(alarms[j].CreatedAt)
	})
	source := func(h store.HeldItem) string {
		if h.Source == "" {
			return ""
		}
		return fmt.Sprintf(tx.src, h.Source)
	}
	lines := make([]string, 0, len(alarms)+len(orphanRecoveries))
	for _, a := range alarms {
		line := fmt.Sprintf("· %s [%s] %s%s", a.CreatedAt.In(loc).Format("15:04"), tx.sev[severityKey(a.Severity)], a.Title, source(a))
		if recoveredAt[a.DedupKey] {
			line += tx.sep + tx.recovered
		}
		lines = append(lines, line)
	}
	for _, r := range orphanRecoveries {
		lines = append(lines, fmt.Sprintf("· %s %s", r.CreatedAt.In(loc).Format("15:04"),
			fmt.Sprintf(tx.recoveredLine, r.Title+source(r))))
	}

	var b strings.Builder
	fmt.Fprintf(&b, tx.head, len(held), strings.Join(parts, " · "))
	shown := lines
	if len(shown) > summaryMaxLines {
		shown = shown[:summaryMaxLines]
	}
	for _, l := range shown {
		b.WriteString("\n")
		b.WriteString(l)
	}
	if rest := len(lines) - len(shown); rest > 0 {
		b.WriteString("\n")
		fmt.Fprintf(&b, tx.more, rest)
	}

	sev := open
	if sev == "" {
		sev = bellapi.SeverityInfo
	}
	title := fmt.Sprintf(tx.titleBare, len(held))
	if w := windowLabel(s.QuietHours); w != "" {
		title = fmt.Sprintf(tx.title, w, len(held))
	}
	return bellapi.RenderedMessage{
		Title:    title,
		Body:     b.String(),
		Severity: sev,
		Lang:     lang,
	}
}

// severityKey maps unknown severities onto "info" for labelling.
func severityKey(sev string) string {
	switch sev {
	case "critical", "error", "warning":
		return sev
	}
	return "info"
}

// windowLabel renders "23:00-07:00" as "23:00–07:00" (typographic dash);
// "" when the subscription no longer has a valid window (edited before
// the summary went out).
func windowLabel(w string) string {
	start, end, err := ParseQuietHours(w)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%02d:%02d–%02d:%02d", start/60, start%60, end/60, end%60)
}
