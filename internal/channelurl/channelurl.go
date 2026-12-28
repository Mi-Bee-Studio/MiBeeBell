// Package channelurl parses/renders universal notification URLs (#129):
// Apprise / Shoutrrr style service URLs and Bell's own bell://export form.
// It is a configuration translator only — it never replaces the channel
// adapters: Parse produces a channel type + config map accepted by the same
// channels table and channel factories.
package channelurl

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Draft is one parsed channel ready to create/export.
type Draft struct {
	Type   string            `json:"type"`
	Config map[string]string `json:"config"`
}

// Parse translates one URL into a channel draft. Unsupported services
// return an error explaining why (surfaced in the import report).
func Parse(raw string) (Draft, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Draft{}, fmt.Errorf("empty url")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Draft{}, fmt.Errorf("bad url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	q := u.Query()
	get := func(k, def string) string {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			return v
		}
		return def
	}
	d := Draft{Config: map[string]string{}}
	// path segments (trimmed)
	segs := []string{}
	for _, s := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	switch scheme {
	case "bell":
		// bell://<type>?k=v&...  (secret values URL-encoded)
		typ := strings.TrimSpace(u.Host)
		if typ == "" {
			return Draft{}, fmt.Errorf("bell:// url needs a channel type host (bell://webhook?url=...)")
		}
		d.Type = typ
		for k, vs := range q {
			if len(vs) > 0 {
				d.Config[k] = vs[0]
			}
		}
		if len(d.Config) == 0 {
			return Draft{}, fmt.Errorf("bell://%s has no config parameters", typ)
		}
		return d, nil
	case "webhook", "json", "form", "generic", "generic+https", "generic+http":
		hostPath := u.Host + u.Path
		if hostPath == "" {
			return Draft{}, fmt.Errorf("webhook url missing host/path")
		}
		tls := scheme != "generic+http"
		if scheme == "webhook" && u.Port() == "80" {
			tls = false
		}
		s := "https"
		if !tls {
			s = "http"
		}
		// webhook://host/path → https://host/path; json://host/path too
		if scheme == "generic+http" {
			s = "http"
		}
		target := s + "://" + hostPath
		if rq := u.RawQuery; rq != "" {
			target += "?" + rq
		}
		d.Type = "webhook"
		d.Config["url"] = target
		if sec := get("secret", ""); sec != "" {
			d.Config["secret"] = sec
		}
		return d, nil
	case "discord":
		// discord://webhook_id/webhook_token
		if len(segs) >= 2 {
			d.Type = "discord_webhook"
			d.Config["url"] = fmt.Sprintf("https://discord.com/api/webhooks/%s/%s", segs[0], segs[1])
			return d, nil
		}
		if u.Host != "" && len(segs) == 1 {
			d.Type = "discord_webhook"
			d.Config["url"] = fmt.Sprintf("https://discord.com/api/webhooks/%s/%s", u.Host, segs[0])
			return d, nil
		}
		return Draft{}, fmt.Errorf("discord url wants discord://webhook_id/webhook_token")
	case "slack":
		// slack://token_a/token_b/token_c (optional #channel ignored)
		parts := []string{}
		if u.User != nil {
			parts = append(parts, u.User.Username())
			if pw, ok := u.User.Password(); ok {
				parts = append(parts, pw)
			}
		}
		parts = append(parts, strings.Split(u.Host, "/")...)
		parts = append(parts, segs...)
		clean := parts[:0]
		for _, p := range parts {
			if p != "" {
				clean = append(clean, p)
			}
		}
		if len(clean) < 3 {
			return Draft{}, fmt.Errorf("slack url wants slack://tokenA/tokenB/tokenC")
		}
		d.Type = "slack_webhook"
		d.Config["url"] = fmt.Sprintf("https://hooks.slack.com/services/%s/%s/%s", clean[0], clean[1], clean[2])
		return d, nil
	case "tgram", "telegram":
		// tgram://bot_token/chat_id  | telegram://bot_token@telegram?chats=chat_id
		token := ""
		chat := ""
		if u.User != nil {
			token = u.User.Username()
			if pw, ok := u.User.Password(); ok && token == "" {
				token = pw
			}
		}
		if u.Host != "" && u.Host != "telegram" {
			if token == "" {
				token = u.Host
			} else if len(segs) > 0 {
				chat = segs[0]
			}
		}
		if len(segs) > 0 {
			if chat == "" {
				chat = segs[len(segs)-1]
			}
			if token == "" {
				token = segs[0]
			}
		}
		if chats := get("chats", get("chat_id", "")); chats != "" {
			chat = strings.Split(chats, ",")[0]
		}
		if token == "" {
			return Draft{}, fmt.Errorf("telegram url wants tgram://bot_token/chat_id")
		}
		d.Type = "telegram"
		d.Config["token"] = token
		if chat != "" {
			d.Config["chat_id"] = chat
		}
		return d, nil
	case "ntfy", "ntfys":
		// ntfy://[user:pass@]host/topic  | ntfy://topic@host?  also ntfy://host/topic?token=
		host := u.Host
		topic := ""
		if len(segs) > 0 {
			topic = segs[len(segs)-1]
		}
		if u.User != nil && strings.HasPrefix(raw, scheme+"://") && !strings.Contains(u.User.String(), ":") && len(segs) == 0 {
			// Apprise style ntfy://topic@host
			topic = u.User.Username()
		}
		if topic == "" {
			if t := get("topic", ""); t != "" {
				topic = t
			}
		}
		if host == "" || topic == "" {
			return Draft{}, fmt.Errorf("ntfy url wants ntfy://host/topic")
		}
		base := "https://" + host
		if scheme == "ntfy" && (strings.HasSuffix(host, ":80") || u.Query().Get("insecure") == "1") {
			base = "http://" + host
		}
		d.Type = "ntfy"
		d.Config["server"] = base
		d.Config["topic"] = topic
		if t := get("token", get("auth", "")); t != "" {
			d.Config["token"] = t
		}
		return d, nil
	case "bark":
		// bark://device_key@host  | bark://host/device_key  | bark://key@host/group
		key := ""
		host := u.Host
		if u.User != nil {
			key = u.User.Username()
		}
		if key == "" && len(segs) > 0 {
			key = segs[len(segs)-1]
			if len(segs) > 1 {
				d.Config["group"] = segs[0]
			}
		}
		if key == "" {
			return Draft{}, fmt.Errorf("bark url wants bark://device_key@host")
		}
		d.Type = "bark"
		d.Config["key"] = key
		if host == "" {
			host = "api.day.app"
		}
		base := "https://" + host
		if strings.HasSuffix(host, ":80") {
			base = "http://" + strings.TrimSuffix(host, ":80")
		}
		d.Config["server"] = base
		if g := get("group", ""); g != "" {
			d.Config["group"] = g
		}
		return d, nil
	case "pushover":
		// pushover://app_token@user_key  | pushover://token:user@...
		token := ""
		user := ""
		if u.User != nil {
			token = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				user = pw
			}
		}
		if user == "" && len(segs) > 0 {
			user = segs[0]
		}
		if user == "" && u.Host != "" {
			user = u.Host
		}
		if token == "" || user == "" {
			return Draft{}, fmt.Errorf("pushover url wants pushover://app_token@user_key")
		}
		d.Type = "pushover"
		d.Config["token"] = token
		d.Config["user"] = user
		return d, nil
	case "smtp", "smtps", "mailto":
		// smtp://user:pass@host:port/?from=a@b&to=c@d
		host := u.Hostname()
		port := u.Port()
		if u.User != nil {
			d.Config["username"] = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				d.Config["password"] = pw
			}
		}
		if host == "" {
			return Draft{}, fmt.Errorf("smtp url wants smtp://user:pass@host:port?from=&to=")
		}
		d.Type = "smtp"
		d.Config["host"] = host
		if port == "" {
			if scheme == "smtps" || scheme == "mailto" {
				port = "587"
			} else {
				port = "25"
			}
		}
		d.Config["port"] = port
		from := get("from", "")
		to := get("to", "")
		if from == "" && u.User != nil {
			if u.User.Username() != "" && strings.Contains(u.User.Username(), "@") {
				from = u.User.Username()
			}
		}
		if from == "" {
			return Draft{}, fmt.Errorf("smtp url needs from= (or user@domain)")
		}
		if to == "" {
			return Draft{}, fmt.Errorf("smtp url needs to= recipient address")
		}
		d.Config["from"] = from
		d.Config["to"] = to
		return d, nil
	case "feishu", "lark":
		if len(segs) >= 1 {
			d.Type = "feishu_robot"
			if strings.HasPrefix(segs[0], "https:") || strings.HasPrefix(raw, "feishu://https") {
				d.Config["webhook"] = "https://" + strings.Join(segs, "/")
			} else {
				d.Config["webhook"] = "https://open.feishu.cn/open-apis/bot/v2/hook/" + segs[0]
			}
			if s := get("secret", ""); s != "" {
				d.Config["secret"] = s
			}
			return d, nil
		}
		if u.Host != "" {
			d.Type = "feishu_robot"
			d.Config["webhook"] = "https://open.feishu.cn/open-apis/bot/v2/hook/" + u.Host
			if s := get("secret", ""); s != "" {
				d.Config["secret"] = s
			}
			return d, nil
		}
		return Draft{}, fmt.Errorf("feishu url wants feishu://token or feishu://token?secret=")
	case "wecom", "qywx", "weixin":
		key := u.Host
		if key == "" && len(segs) > 0 {
			key = segs[len(segs)-1]
		}
		if key == "" {
			return Draft{}, fmt.Errorf("wecom url wants wecom://robot_key")
		}
		d.Type = "wecom_robot"
		d.Config["key"] = key
		return d, nil
	case "dingtalk":
		token := u.Host
		if token == "" && len(segs) > 0 {
			token = segs[len(segs)-1]
		}
		if token == "" {
			return Draft{}, fmt.Errorf("dingtalk url wants dingtalk://access_token")
		}
		d.Type = "dingtalk_robot"
		d.Config["token"] = token
		if s := get("secret", ""); s != "" {
			d.Config["secret"] = s
		}
		return d, nil
	case "line":
		token := ""
		to := get("to", "")
		if u.User != nil {
			token = u.User.Username()
		}
		if token == "" && u.Host != "" {
			token = u.Host
		}
		if len(segs) > 0 && to == "" {
			to = segs[len(segs)-1]
		}
		if token == "" {
			return Draft{}, fmt.Errorf("line url wants line://token@...?to=userId")
		}
		d.Type = "line"
		d.Config["token"] = token
		if to != "" {
			d.Config["to"] = to
		}
		return d, nil
	case "twilio":
		sid, secret := "", ""
		if u.User != nil {
			sid = u.User.Username()
			secret, _ = u.User.Password()
		}
		from, to := u.Host, ""
		if len(segs) >= 1 {
			to = segs[0]
		}
		if len(segs) >= 2 && from == "" {
			from, to = segs[0], segs[1]
		}
		if sid == "" || secret == "" || from == "" || to == "" {
			return Draft{}, fmt.Errorf("twilio url wants twilio://account_sid:auth_token@from/to")
		}
		d.Type = "twilio"
		d.Config["account_sid"] = sid
		d.Config["auth_token"] = secret
		d.Config["from"] = from
		d.Config["to"] = to
		return d, nil
	case "pagerduty":
		rk := u.Host
		if rk == "" && len(segs) > 0 {
			rk = segs[len(segs)-1]
		}
		if rk == "" {
			return Draft{}, fmt.Errorf("pagerduty url wants pagerduty://routing_key")
		}
		d.Type = "pagerduty"
		d.Config["routing_key"] = rk
		return d, nil
	case "opsgenie":
		key := u.Host
		if key == "" && len(segs) > 0 {
			key = segs[len(segs)-1]
		}
		if key == "" {
			return Draft{}, fmt.Errorf("opsgenie url wants opsgenie://api_key")
		}
		d.Type = "opsgenie"
		d.Config["api_key"] = key
		return d, nil
	case "gotify", "matrix", "rocketchat", "mattermost", "teams", "msteams", "email", "sms":
		return Draft{}, fmt.Errorf("%s:// is not mapped to a Bell channel yet (see docs/extensibility.md)", scheme)
	default:
		return Draft{}, fmt.Errorf("unsupported scheme %q", scheme)
	}
}

// Format renders a channel config as a portable bell:// URL. hidden lists
// config keys to mask as *** (callers exporting without secrets include
// secret-ish keys).
func Format(typ string, cfg map[string]string, hidden map[string]bool) string {
	q := url.Values{}
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := cfg[k]
		if hidden[k] && v != "" {
			v = "***"
		}
		q.Set(k, v)
	}
	return "bell://" + typ + "?" + q.Encode()
}
