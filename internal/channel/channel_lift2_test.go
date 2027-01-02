package channel

// channel_lift2_test.go（覆盖率整改 2026-12-15）：补 mailpool 配额门的
// 失败分支（限流器故障 fail-open、min_interval 戳读取失败、戳写入失败）、
// SetMailQuota 装配、netSMTPSend 真实传输（回环最小 SMTP 桩）、mqtt_out
// 默认传输的发布成功路径（回环最小 MQTT broker 桩）与 issue 渠道的
// 恢复配对失败分支。全程只碰 127.0.0.1 回环，无真实外呼。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── mailpool：配额门失败分支 ─────────────────────────────────────────

// liftLimiter 在 fakeLimiter 之上注入故障，覆盖 fail-open / 戳读写失败分支。
type liftLimiter struct {
	inner         *fakeLimiter
	failAllow     map[string]bool // key|bucket → Allow 报错（fail-open 路径）
	failStamp     bool
	failLastStamp bool
}

func (l *liftLimiter) Allow(key, bucket string, limit int, now time.Time) (bool, error) {
	if l.failAllow[key+"|"+bucket] {
		return false, errors.New("limiter down")
	}
	return l.inner.Allow(key, bucket, limit, now)
}

func (l *liftLimiter) Refund(key, bucket string, now time.Time) error {
	return l.inner.Refund(key, bucket, now)
}

func (l *liftLimiter) LastStamp(key string) (time.Time, error) {
	if l.failLastStamp {
		return time.Time{}, errors.New("stamp read failed")
	}
	return l.inner.LastStamp(key)
}

func (l *liftLimiter) Stamp(key string, now time.Time) error {
	if l.failStamp {
		return errors.New("stamp write failed")
	}
	return l.inner.Stamp(key, now)
}

func TestLiftSetMailQuotaWiring(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := newFakeLimiter()
	SetMailQuota(lim)
	assert.Same(t, lim, mailQuota, "SetMailQuota 必须装配到包级配额后端")
}

func TestLiftParseMailPoolLegacyErrors(t *testing.T) {
	// 只给 host 不给 from：legacy 校验缺 from 的分支
	_, err := parseMailPool(map[string]string{"host": "smtp.a.com"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `config key "from"`)

	// per_recipient_per_hour 非数字（此前 "-3" 走的是 n<0 分支）
	_, err = parseMailPool(map[string]string{
		"host": "smtp.a.com", "from": "a@example.com", "per_recipient_per_hour": "abc"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "per_recipient_per_hour")
}

// 限流器故障时收件人门 fail-open：邮件不能因为配额基础设施抖动而丢。
func TestLiftGateRecipientsFailOpen(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	mailQuota = &liftLimiter{inner: newFakeLimiter(), failAllow: map[string]bool{
		"rcpt:a@x.com|hour": true, // 限流器对该收件人报错
	}}

	p := poolFrom(t, map[string]string{
		"accounts_json":          `[{"host":"smtp.a.com","from":"a@example.com"}]`,
		"per_recipient_per_hour": "2",
	})
	kept, err := p.gateRecipients(mailNow, []string{"a@x.com", "b@x.com"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a@x.com", "b@x.com"}, kept, "限流器故障必须 fail-open 全量保留")
}

// accountOpen：配额检查报错 fail-open、戳读取失败忽略 min_interval、
// min_interval 内直接拒绝（绕过 round-robin 直接单测该方法）。
func TestLiftAccountOpenGates(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	lim := &liftLimiter{inner: newFakeLimiter(), failAllow: map[string]bool{
		"acct:0|hour": true, "acct:0|day": true, "acct:0|month": true,
	}}
	mailQuota = lim

	p := poolFrom(t, map[string]string{
		"accounts_json": `[{"host":"smtp.a.com","from":"a@example.com"}]`})
	a := p.accounts[0]
	require.True(t, p.accountOpen(a, 0, mailNow), "配额检查故障 → fail-open 放行")

	// min_interval：戳读取失败 → 忽略间隔放行；间隔内 → 拒绝；间隔后 → 放行
	a.MinIntervalSeconds = 60
	lim.failLastStamp = true
	require.True(t, p.accountOpen(a, 0, mailNow), "戳读取失败 → 忽略 min_interval 放行")

	lim.failLastStamp = false
	lim.inner.stamps["acct-last:0"] = mailNow
	require.False(t, p.accountOpen(a, 0, mailNow.Add(5*time.Second)), "min_interval 内必须拒绝")
	require.True(t, p.accountOpen(a, 0, mailNow.Add(90*time.Second)), "间隔过后放行")
}

// deliver 在戳写入失败时只告警不失败（配额后端抖动不丢邮件）。
func TestLiftDeliverStampFailureWarnsOnly(t *testing.T) {
	old := mailQuota
	t.Cleanup(func() { mailQuota = old })
	mailQuota = &liftLimiter{inner: newFakeLimiter(), failStamp: true}

	p := poolFrom(t, map[string]string{
		"accounts_json": `[{"host":"smtp.a.com","from":"a@example.com","min_interval_seconds":60}]`})
	p.send = func(string, string, string, string, []string, []byte) error { return nil }
	require.NoError(t, p.deliver(mailNow, []string{"o@example.com"}, "s", "b"),
		"戳写入失败只告警，发送照常成功")
}

// ── smtp：netSMTPSend 真实传输（回环最小 SMTP 桩）────────────────────

// liftSMTPSrv 起一个只讲最小 SMTP 对话的回环桩：220 → 250(EHLO 多行) →
// 235(AUTH) → 250(MAIL/RCPT) → 354(DATA) → 250(.) → 221(QUIT)。
func liftSMTPSrv(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		_, _ = conn.Write([]byte("220 lift.test ESMTP\r\n"))
		br := bufio.NewReader(conn)
		inData := false
		for {
			line, rerr := br.ReadString('\n')
			if rerr != nil {
				return
			}
			if inData {
				if strings.TrimRight(line, "\r\n") == "." {
					inData = false
					_, _ = conn.Write([]byte("250 queued\r\n"))
				}
				continue
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			write := func(s string) { _, _ = conn.Write([]byte(s)) }
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				write("250-lift.test\r\n250-AUTH PLAIN\r\n250 OK\r\n")
			case strings.HasPrefix(cmd, "AUTH"):
				write("235 ok\r\n")
			case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				write("250 ok\r\n")
			case strings.HasPrefix(cmd, "DATA"):
				inData = true
				write("354 go\r\n")
			case strings.HasPrefix(cmd, "QUIT"):
				write("221 bye\r\n")
				return
			default:
				write("250 ok\r\n")
			}
		}
	}()
	return ln.Addr().String()
}

func TestLiftNetSMTPSend(t *testing.T) {
	// 带认证（PLAIN，loopback 允许非 TLS）
	addr := liftSMTPSrv(t)
	require.NoError(t, netSMTPSend(addr, "user", "pass", "bell@example.com",
		[]string{"a@x.com", "b@x.com"}, []byte("From: bell@example.com\r\n\r\nhi")))

	// 不带认证：auth 保持 nil
	addr2 := liftSMTPSrv(t)
	require.NoError(t, netSMTPSend(addr2, "", "", "bell@example.com",
		[]string{"a@x.com"}, []byte("hi")))

	// 连接失败 → 错误上抛
	require.Error(t, netSMTPSend("127.0.0.1:1", "u", "p", "f@x", []string{"a@x"}, []byte("m")))
}

// ── mqtt_out：默认传输的发布成功路径（回环最小 broker 桩）────────────

// liftMQTTReadPacket 读一个 MQTT 包：返回固定头首字节与剩余字节。
func liftMQTTReadPacket(conn net.Conn) (byte, []byte, error) {
	hdr := make([]byte, 1)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return 0, nil, err
	}
	mul, rem := 1, 0
	for {
		var b [1]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return 0, nil, err
		}
		rem += int(b[0]&0x7F) * mul
		if b[0]&0x80 == 0 {
			break
		}
		mul *= 128
	}
	body := make([]byte, rem)
	if rem > 0 {
		if _, err := io.ReadFull(conn, body); err != nil {
			return 0, nil, err
		}
	}
	return hdr[0], body, nil
}

func TestLiftMQTTRealTransportPublish(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	gotPublish := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		for {
			hdr, body, err := liftMQTTReadPacket(conn)
			if err != nil {
				return
			}
			switch hdr >> 4 {
			case 1: // CONNECT → CONNACK(成功)
				_, _ = conn.Write([]byte{0x20, 0x02, 0x00, 0x00})
			case 3: // PUBLISH → 解出 QoS 包 id，回 PUBACK
				qos := (hdr >> 1) & 0x03
				if qos == 0 {
					select {
					case gotPublish <- body:
					default:
					}
					return
				}
				topicLen := int(body[0])<<8 | int(body[1])
				pid := body[2+topicLen : 4+topicLen]
				select {
				case gotPublish <- body[4+topicLen:]:
				default:
				}
				_, _ = conn.Write([]byte{0x40, 0x02, pid[0], pid[1]})
			case 14: // DISCONNECT → 收尾
				return
			}
		}
	}()

	ch, err := Build("mqtt_out", map[string]string{
		"broker": "tcp://" + ln.Addr().String(), "topic": "lift/topic"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()),
		"真实一次性传输（connect → publish → disconnect）应打通")
	select {
	case payload := <-gotPublish:
		var m map[string]any
		require.NoError(t, json.Unmarshal(payload, &m))
		assert.Equal(t, msg().Title, m["title"], "发布的 payload 必须是渲染后的 JSON")
	case <-time.After(2 * time.Second):
		t.Fatal("broker 没收到 PUBLISH")
	}
}

// ── issue：恢复配对的失败分支 ────────────────────────────────────────

func liftIssueSrv(t *testing.T, respond func(r *http.Request) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, body := respond(r)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// liftIssueMsg 构造恢复（resolved）语义的测试消息：本文件所有 issue 渠道
// 用例走恢复配对路径。
func liftIssueMsg(dedup string) bellapi.RenderedMessage {
	m := msg()
	m.Resolved = true
	m.DedupKey = dedup
	return m
}

func TestLiftIssueRequestTransportErrors(t *testing.T) {
	srv := liftIssueSrv(t, func(*http.Request) (int, string) { return 200, `{}` })
	ch, err := Build("issue", map[string]string{
		"provider": "github", "repo": "o/r", "token": "T", "api_base": srv.URL})
	require.NoError(t, err)
	ic := ch.(*issueChannel)

	_, err = ic.issueRequest(context.Background(), http.MethodGet, "://bad", nil, nil)
	require.ErrorContains(t, err, "build request")

	_, err = ic.issueRequest(context.Background(), http.MethodGet, liftClosed, nil, nil)
	require.ErrorContains(t, err, "issue: request:")
}

func TestLiftIssueGitHubRecoveryFailures(t *testing.T) {
	cfg := func(apiBase string) map[string]string {
		return map[string]string{"provider": "github", "repo": "o/r", "token": "T", "api_base": apiBase}
	}

	// 搜索接口 500 → 恢复放弃配对（错误上抛）
	srv := liftIssueSrv(t, func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/search/issues") {
			return 500, "boom"
		}
		return 200, `{"number":7}`
	})
	ch, err := Build("issue", cfg(srv.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ch.Send(context.Background(), liftIssueMsg("dk-9")), "http 500")

	// 搜索结果不是 JSON
	srv2 := liftIssueSrv(t, func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/search/issues") {
			return 200, "not-json["
		}
		return 200, `{}`
	})
	ch2, err := Build("issue", cfg(srv2.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ch2.Send(context.Background(), liftIssueMsg("dk-9")), "search decode")

	// 搜索命中，但关单评论失败
	srv3 := liftIssueSrv(t, func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/search/issues") {
			return 200, `{"items":[{"number":7,"title":"[dk-9] cam offline"}]}`
		}
		if strings.Contains(r.URL.Path, "/comments") {
			return 500, "comment rejected"
		}
		return 200, `{}`
	})
	ch3, err := Build("issue", cfg(srv3.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ch3.Send(context.Background(), liftIssueMsg("dk-9")), "http 500")
}

func TestLiftIssueGitLabRecoveryFailures(t *testing.T) {
	cfg := func(apiBase string) map[string]string {
		return map[string]string{"provider": "gitlab", "project_id": "9", "token": "T", "api_base": apiBase}
	}
	srch := func(code int, body string) func(*http.Request) (int, string) {
		return func(r *http.Request) (int, string) {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues") {
				return code, body
			}
			return 200, `{}`
		}
	}

	// 恢复但无 dedup_key → 无可配对，直接 no-op
	srv := liftIssueSrv(t, srch(500, "boom"))
	ch, err := Build("issue", cfg(srv.URL))
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), liftIssueMsg("")), "无 dedup_key 的恢复是无害 no-op")

	// 搜索 500
	ch2, err := Build("issue", cfg(srv.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ch2.Send(context.Background(), liftIssueMsg("dk-9")), "http 500")

	// 搜索结果不是 JSON
	srv3 := liftIssueSrv(t, srch(200, "not-json["))
	ch3, err := Build("issue", cfg(srv3.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ch3.Send(context.Background(), liftIssueMsg("dk-9")), "search decode")

	// 搜索命中但标题不含标记 → 跳过 → 循环结束返回 nil
	srv4 := liftIssueSrv(t, srch(200, `[{"iid":5,"title":"unrelated"}]`))
	ch4, err := Build("issue", cfg(srv4.URL))
	require.NoError(t, err)
	require.NoError(t, ch4.Send(context.Background(), liftIssueMsg("dk-9")),
		"标题不含 [dedup_key] 的 issue 不配对，最终 no-op")

	// 命中但留评论失败
	srv5 := liftIssueSrv(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/issues") {
			return 200, `[{"iid":5,"title":"[dk-9] cam offline"}]`
		}
		if strings.Contains(r.URL.Path, "/notes") {
			return 500, "note rejected"
		}
		return 200, `{}`
	})
	ch5, err := Build("issue", cfg(srv5.URL))
	require.NoError(t, err)
	require.ErrorContains(t, ch5.Send(context.Background(), liftIssueMsg("dk-9")), "http 500")
}

func TestLiftIssueGitLabCreateWithLabels(t *testing.T) {
	var labels any
	srv := liftIssueSrv(t, func(r *http.Request) (int, string) {
		var body map[string]any
		_ = jsonDecode(r, &body)
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues") {
			labels = body["labels"]
		}
		return 201, `{"iid":3}`
	})
	ch, err := Build("issue", map[string]string{
		"provider": "gitlab", "project_id": "9", "token": "T", "labels": "p1,cam", "api_base": srv.URL})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.Equal(t, "p1,cam", labels, "gitlab 开单的 labels 必须是逗号串")
}
