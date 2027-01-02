package email

// 覆盖率补齐：liveMailSource + pollOnce 全链路（自建最小 IMAP TLS 服务打桩，
// 不做真实外呼），以及解析/兜底分支。go-imap v2 自带内存服务在 beta.10 的
// SEARCH 有回归（见 mailSource 注释），故这里手写一份极简协议响应。

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
)

// ── 最小 IMAP TLS 服务（仅实现 pollOnce 用到的五个动词） ─────────────────

type imapBehavior struct {
	loginOK     bool // LOGIN 是否成功
	selectOK    bool // SELECT 是否成功
	searchEmpty bool // SEARCH 返回空集
	storeOK     bool // STORE 是否成功
}

func newTestTLSCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// startFakeIMAP 起一个仅存活在本测试内的 IMAP TLS 服务，返回监听端口。
func startFakeIMAP(t *testing.T, b imapBehavior) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	cert := newTestTLSCert(t)
	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go handleIMAPConn(conn, cert, b)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

func handleIMAPConn(raw net.Conn, cert tls.Certificate, b imapBehavior) {
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = raw.Close() }()
	conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}})
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("* OK [CAPABILITY IMAP4rev1] ready\r\n"))
	br := bufio.NewReader(conn)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(strings.TrimRight(line, "\r\n"))
		if len(fields) < 2 {
			_, _ = conn.Write([]byte("* BAD malformed\r\n"))
			continue
		}
		tag, cmd := fields[0], strings.ToUpper(fields[1])
		switch cmd {
		case "CAPABILITY":
			_, _ = conn.Write([]byte("* CAPABILITY IMAP4rev1\r\n" + tag + " OK CAPABILITY completed\r\n"))
		case "LOGIN":
			if b.loginOK {
				_, _ = conn.Write([]byte(tag + " OK LOGIN completed\r\n"))
			} else {
				_, _ = conn.Write([]byte(tag + " NO [AUTHENTICATIONFAILED] bad credentials\r\n"))
			}
		case "SELECT":
			if b.selectOK {
				_, _ = conn.Write([]byte("* FLAGS (\\Seen \\Answered)\r\n* 2 EXISTS\r\n" +
					"* OK [UIDVALIDITY 1] UIDs valid\r\n" + tag + " OK [READ-WRITE] SELECT completed\r\n"))
			} else {
				_, _ = conn.Write([]byte(tag + " NO no such mailbox\r\n"))
			}
		case "SEARCH":
			if b.searchEmpty {
				_, _ = conn.Write([]byte("* SEARCH\r\n" + tag + " OK SEARCH completed\r\n"))
			} else {
				// 注意：go-imap v2 beta.10 客户端只在 ESEARCH 里回填
				// SearchData.Count，searchUnseen 以 Count>0 判空，故用
				// ESEARCH 形式应答（合法 IMAP，RFC 4731）。
				_, _ = conn.Write([]byte("* ESEARCH (TAG " + tag + ") ALL 1:2 COUNT 2\r\n" +
					tag + " OK SEARCH completed\r\n"))
			}
		case "FETCH":
			for seq := 1; seq <= 2; seq++ {
				_, _ = conn.Write([]byte(liveFetchResponse(seq)))
			}
			_, _ = conn.Write([]byte(tag + " OK FETCH completed\r\n"))
		case "STORE":
			if b.storeOK {
				_, _ = conn.Write([]byte(tag + " OK STORE completed\r\n"))
			} else {
				_, _ = conn.Write([]byte(tag + " NO store failed\r\n"))
			}
		case "LOGOUT":
			_, _ = conn.Write([]byte("* BYE\r\n" + tag + " OK LOGOUT completed\r\n"))
			return
		default:
			_, _ = conn.Write([]byte(tag + " BAD unknown command\r\n"))
		}
	}
}

// liveFetchResponse 手写一条 FETCH 应答（ENVELOPE + HEADER/TEXT 字面量）。
func liveFetchResponse(seq int) string {
	header := "Content-Type: text/plain; charset=utf-8\r\n\r\n"
	text := fmt.Sprintf("body of mail %d\r\n", seq)
	env := fmt.Sprintf(
		`("Thu, 01 Jan 2026 09:00:00 +0000" "disk full" (("Alert" NIL "alert" "src.com")) `+
			`NIL NIL NIL NIL NIL NIL "<m%d@src.com>")`, seq)
	return fmt.Sprintf("* %d FETCH (ENVELOPE %s BODY[HEADER] {%d}\r\n%s BODY[TEXT] {%d}\r\n%s)\r\n",
		seq, env, len(header), header, len(text), text)
}

func livePollerCfg(t *testing.T, port int) (*Poller, *fakeBus) {
	t.Helper()
	cfg := config.EmailIngest{
		Host: "127.0.0.1", Port: port, Username: "u", Password: "p",
		TLSSkipVerify: true, PollSeconds: 30,
	}
	bus := &fakeBus{}
	p, err := New(cfg, nil, bus, nil)
	require.NoError(t, err)
	return p, bus
}

// pollOnce 全链路：拨号 → 登录 → 选中 → SEARCH → FETCH → 发布 → STORE \Seen。
func TestLiftPollOnceHappyPath(t *testing.T) {
	port := startFakeIMAP(t, imapBehavior{loginOK: true, selectOK: true, storeOK: true})
	p, bus := livePollerCfg(t, port)
	p.pollOnce(t.Context())
	require.Equal(t, 2, bus.events, "两封未读邮件都应发布事件")
	require.NotNil(t, bus.last)
	assert.Equal(t, "email:m2@src.com", bus.last.DedupKey, "Message-ID 作为 dedup key（客户端剥去尖括号）")
	assert.Equal(t, "disk full", bus.last.Title)
}

// 登录失败：告警日志后返回，不发布任何事件。
func TestLiftPollOnceLoginFails(t *testing.T) {
	port := startFakeIMAP(t, imapBehavior{loginOK: false})
	p, bus := livePollerCfg(t, port)
	p.pollOnce(t.Context())
	assert.Zero(t, bus.events, "登录失败不应发布事件")
}

// SELECT 失败：同样静默降级。
func TestLiftPollOnceSelectFails(t *testing.T) {
	port := startFakeIMAP(t, imapBehavior{loginOK: true, selectOK: false})
	p, bus := livePollerCfg(t, port)
	p.pollOnce(t.Context())
	assert.Zero(t, bus.events, "选中邮箱失败不应发布事件")
}

// SEARCH 空集：searchUnseen 返回空 → 不 FETCH、不发布。
func TestLiftPollOnceSearchEmpty(t *testing.T) {
	port := startFakeIMAP(t, imapBehavior{loginOK: true, selectOK: true, searchEmpty: true})
	p, bus := livePollerCfg(t, port)
	p.pollOnce(t.Context())
	assert.Zero(t, bus.events, "空搜索不应发布事件")
}

// STORE 失败：事件已发布（邮件保持未读，下轮重试不会重复——dedup 兜底）。
func TestLiftPollOnceStoreFails(t *testing.T) {
	port := startFakeIMAP(t, imapBehavior{loginOK: true, selectOK: true, storeOK: false})
	p, bus := livePollerCfg(t, port)
	p.pollOnce(t.Context())
	assert.Equal(t, 2, bus.events, "store 失败不影响本轮已发布事件")
}

// fetch 出错包装后上抛（调用方记 warn）。
func TestLiftPollFromFetchError(t *testing.T) {
	p, err := New(testCfg(), nil, &fakeBus{}, nil)
	require.NoError(t, err)
	src := &errFetchSource{fakeSource: fakeSource{set: testSeqSet(t, 1, 1)}, fetchErr: errors.New("fetch boom")}
	err = p.pollFrom(src)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fetch")
	assert.Contains(t, err.Error(), "fetch boom")
}

type errFetchSource struct {
	fakeSource
	fetchErr error
}

func (f *errFetchSource) fetch(imap.SeqSet) ([]*imapclient.FetchMessageBuffer, error) {
	return nil, f.fetchErr
}

// 畸形消息（无 Envelope / 缺 BODY 段）被跳过，不中断整轮。
func TestLiftPollFromSkipsMalformedMessages(t *testing.T) {
	bus := &fakeBus{}
	p, err := New(testCfg(), nil, bus, nil)
	require.NoError(t, err)
	src := &fakeSource{
		set: testSeqSet(t, 1, 3),
		msgs: []*imapclient.FetchMessageBuffer{
			{SeqNum: 1}, // 无 Envelope
			{SeqNum: 2, Envelope: &imap.Envelope{Subject: "x"}, // 缺 TEXT 段
				BodySection: []imapclient.FetchBodySectionBuffer{
					{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader}},
				}},
			testMail(3, "alert@src.com", "ok mail", "<m3@x>"),
		},
	}
	require.NoError(t, p.pollFrom(src))
	assert.Equal(t, 1, bus.events, "只有完整的一封发布")
	require.Len(t, src.seenSets, 1, "处理过的邮件标记 Seen")
}

// firstAddress / sectionBytes 的兜底分支。
func TestLiftFirstAddressAndSectionBytes(t *testing.T) {
	assert.Empty(t, firstAddress(nil))
	assert.Empty(t, firstAddress([]imap.Address{{Mailbox: "", Host: "x.com"}}), "缺 mailbox 不算有效地址")
	assert.Equal(t, "a@b.com", firstAddress([]imap.Address{{Mailbox: "a", Host: "b.com"}}))

	m := &imapclient.FetchMessageBuffer{BodySection: []imapclient.FetchBodySectionBuffer{
		{Bytes: []byte("orphan")}, // Section == nil 的段被跳过
		{Section: &imap.FetchItemBodySection{Specifier: imap.PartSpecifierText}, Bytes: []byte("text-bytes")},
	}}
	assert.Nil(t, sectionBytes(m, imap.PartSpecifierHeader), "无匹配段返回 nil")
	assert.Equal(t, []byte("text-bytes"), sectionBytes(m, imap.PartSpecifierText))
}

// 头部无 Content-Type → 直接读 body。
func TestLiftExtractTextNoContentType(t *testing.T) {
	header := []byte("From: a@b.com\r\n\r\n")
	assert.Equal(t, "raw body", extractText(header, []byte("raw body")))
}

// collectParts 兜底：无 boundary 直接返回；嵌套 multipart 递归；非法 Content-Type 按 text/plain 处理。
func TestLiftCollectPartsBranches(t *testing.T) {
	// 无 boundary → collectParts 直接返回，正文为空
	header := []byte("Content-Type: multipart/mixed\r\n\r\n")
	assert.Empty(t, extractText(header, []byte("ignored")), "无 boundary 不解析")

	// 嵌套 multipart + 非法 part Content-Type（perr → 按 text/plain 兜底）
	header = []byte("Content-Type: multipart/mixed; boundary=OUT\r\n\r\n")
	body := []byte(
		"--OUT\r\n" +
			"Content-Type: ???invalid\r\n" +
			"\r\n" +
			"broken part body\r\n" +
			"--OUT\r\n" +
			"Content-Type: multipart/alternative; boundary=IN\r\n" +
			"\r\n" +
			"--IN\r\n" +
			"Content-Type: text/plain; charset=utf-8\r\n" +
			"\r\n" +
			"inner plain\r\n" +
			"--IN\r\n" +
			"Content-Type: text/html; charset=utf-8\r\n" +
			"\r\n" +
			"<b>inner html</b>\r\n" +
			"--IN--\r\n" +
			"--OUT--\r\n")
	assert.Equal(t, "broken part body", extractText(header, body), "非法 Content-Type 的 part 按 text/plain 兜底")
}

// readBody 读失败返回空串。
type liftErrReader struct{}

func (liftErrReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

func TestLiftReadBodyError(t *testing.T) {
	assert.Empty(t, readBody(liftErrReader{}, ""), "读失败返回空串")
}

// decodeCharset：未知字符集原样透传；latin1 正确转 UTF-8。
func TestLiftDecodeCharset(t *testing.T) {
	assert.Equal(t, "abc", decodeCharset([]byte("abc"), "x-unknown-charset"), "未知字符集原样透传")
	assert.Equal(t, "abc", decodeCharset([]byte("abc"), "  "), "空白字符集原样透传")
	assert.Equal(t, "é", decodeCharset([]byte{0xE9}, "iso-8859-1"), "latin1 → UTF-8")
}

// decodeSubject：畸形 base64 的 RFC2047 词回退原串；空串直接返回。
func TestLiftDecodeSubjectFallbacks(t *testing.T) {
	raw := "=?utf-8?B?!!!!?="
	assert.Equal(t, raw, decodeSubject(raw), "不可解码的 subject 原样返回")
	assert.Empty(t, decodeSubject(""))
}
